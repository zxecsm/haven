package imageutil

import (
	"image"
	"image/color"

	xdraw "golang.org/x/image/draw"
)

// scaleDown 通过逐级减半 + 最终轻量缩放代替一步 CatmullRom 核缩放。
// x/image/draw 的核缩放降采样时采样核会随缩放比例放大，巨图一步缩到 320 会非常慢；
// 逐级减半每级只需 2x2 采样，内存峰值也远低于全尺寸副本。
func scaleDown(src image.Image, srcRect image.Rectangle, dstW, dstH int) image.Image {
	dstW, dstH = max(1, dstW), max(1, dstH)
	cur := src
	curRect := srcRect
	for curRect.Dx() > dstW*2 || curRect.Dy() > dstH*2 {
		nextW := max(1, curRect.Dx()/2)
		nextH := max(1, curRect.Dy()/2)
		if curRect.Dx() < 2 || curRect.Dy() < 2 {
			cur = genericScale(cur, curRect, nextW, nextH)
			curRect = cur.Bounds()
			continue
		}
		switch s := cur.(type) {
		case *image.RGBA:
			cur = halveRGBA(s, curRect)
		case *image.YCbCr:
			if s.Rect.Min == (image.Point{}) && curRect.Min.X%2 == 0 && curRect.Min.Y%2 == 0 &&
				s.SubsampleRatio == image.YCbCrSubsampleRatio420 && curRect.In(s.Rect) {
				cur = halveYCbCr420(s, curRect)
			} else {
				cur = genericScale(cur, curRect, nextW, nextH)
			}
		case *flatYCbCr:
			cur = halveFlatYCbCr(s)
		default:
			cur = genericScale(cur, curRect, nextW, nextH)
		}
		curRect = cur.Bounds()
	}
	if flat, ok := cur.(*flatYCbCr); ok {
		cur = flat.toRGBA()
		curRect = cur.Bounds()
	}
	if rgba, ok := cur.(*image.RGBA); ok && curRect == rgba.Bounds() && curRect.Dx() == dstW && curRect.Dy() == dstH {
		return rgba
	}
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), cur, curRect, xdraw.Src, nil)
	return dst
}

func genericScale(src image.Image, srcRect image.Rectangle, dstW, dstH int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, srcRect, xdraw.Src, nil)
	return dst
}

func halveRGBA(src *image.RGBA, sr image.Rectangle) *image.RGBA {
	dw := max(1, sr.Dx()/2)
	dh := max(1, sr.Dy()/2)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for dy := 0; dy < dh; dy++ {
		y0 := sr.Min.Y + dy*2
		r0 := src.Pix[y0*src.Stride+sr.Min.X*4:]
		r1 := src.Pix[(y0+1)*src.Stride+sr.Min.X*4:]
		drow := dst.Pix[dy*dst.Stride:]
		for dx := 0; dx < dw; dx++ {
			o := dx * 8
			d := dx * 4
			drow[d+0] = uint8((uint16(r0[o+0]) + uint16(r0[o+4]) + uint16(r1[o+0]) + uint16(r1[o+4]) + 2) >> 2)
			drow[d+1] = uint8((uint16(r0[o+1]) + uint16(r0[o+5]) + uint16(r1[o+1]) + uint16(r1[o+5]) + 2) >> 2)
			drow[d+2] = uint8((uint16(r0[o+2]) + uint16(r0[o+6]) + uint16(r1[o+2]) + uint16(r1[o+6]) + 2) >> 2)
			drow[d+3] = uint8((uint16(r0[o+3]) + uint16(r0[o+7]) + uint16(r1[o+3]) + uint16(r1[o+7]) + 2) >> 2)
		}
	}
	return dst
}

// flatYCbCr 保存未做色度子采样的 Y/Cb/Cr 平面，中间缩放阶段只在平面字节上求平均，
// 直到接近目标尺寸才转 RGBA，避免每级都做 YCbCr->RGB 转换。
type flatYCbCr struct {
	y, cb, cr []uint8
	width     int
	height    int
}

func newFlatYCbCr(w, h int) *flatYCbCr {
	n := w * h
	return &flatYCbCr{
		y:      make([]uint8, n),
		cb:     make([]uint8, n),
		cr:     make([]uint8, n),
		width:  w,
		height: h,
	}
}

func (f *flatYCbCr) ColorModel() color.Model { return color.YCbCrModel }
func (f *flatYCbCr) Bounds() image.Rectangle { return image.Rect(0, 0, f.width, f.height) }
func (f *flatYCbCr) At(x, y int) color.Color {
	i := y*f.width + x
	return color.YCbCr{Y: f.y[i], Cb: f.cb[i], Cr: f.cr[i]}
}

func (f *flatYCbCr) toRGBA() *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, f.width, f.height))
	for y := 0; y < f.height; y++ {
		row := y * dst.Stride
		base := y * f.width
		for x := 0; x < f.width; x++ {
			i := base + x
			r, g, b := color.YCbCrToRGB(f.y[i], f.cb[i], f.cr[i])
			d := row + x*4
			dst.Pix[d+0] = r
			dst.Pix[d+1] = g
			dst.Pix[d+2] = b
			dst.Pix[d+3] = 255
		}
	}
	return dst
}

// halveYCbCr420 直接按 2x2 块平均 Y 平面，并复用对应的 4:2:0 色度样本。
func halveYCbCr420(src *image.YCbCr, sr image.Rectangle) *flatYCbCr {
	dw := max(1, sr.Dx()/2)
	dh := max(1, sr.Dy()/2)
	dst := newFlatYCbCr(dw, dh)
	for dy := 0; dy < dh; dy++ {
		y0 := sr.Min.Y + dy*2
		r0 := y0*src.YStride + sr.Min.X
		r1 := (y0+1)*src.YStride + sr.Min.X
		cRow := (y0/2)*src.CStride + sr.Min.X/2
		dBase := dy * dw
		for dx := 0; dx < dw; dx++ {
			x := dx * 2
			i := dBase + dx
			dst.y[i] = uint8((uint16(src.Y[r0+x]) + uint16(src.Y[r0+x+1]) +
				uint16(src.Y[r1+x]) + uint16(src.Y[r1+x+1]) + 2) >> 2)
			ci := cRow + dx
			dst.cb[i] = src.Cb[ci]
			dst.cr[i] = src.Cr[ci]
		}
	}
	return dst
}

func halveFlatYCbCr(src *flatYCbCr) *flatYCbCr {
	dw := max(1, src.width/2)
	dh := max(1, src.height/2)
	dst := newFlatYCbCr(dw, dh)
	for dy := 0; dy < dh; dy++ {
		o0 := dy * 2 * src.width
		o1 := o0 + src.width
		dBase := dy * dw
		for dx := 0; dx < dw; dx++ {
			x := dx * 2
			i := dBase + dx
			dst.y[i] = uint8((uint16(src.y[o0+x]) + uint16(src.y[o0+x+1]) +
				uint16(src.y[o1+x]) + uint16(src.y[o1+x+1]) + 2) >> 2)
			dst.cb[i] = uint8((uint16(src.cb[o0+x]) + uint16(src.cb[o0+x+1]) +
				uint16(src.cb[o1+x]) + uint16(src.cb[o1+x+1]) + 2) >> 2)
			dst.cr[i] = uint8((uint16(src.cr[o0+x]) + uint16(src.cr[o0+x+1]) +
				uint16(src.cr[o1+x]) + uint16(src.cr[o1+x+1]) + 2) >> 2)
		}
	}
	return dst
}
