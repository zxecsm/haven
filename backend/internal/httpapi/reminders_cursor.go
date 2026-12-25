package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"math"

	"github.com/zxecsm/haven/backend/internal/apperr"
)

const reminderMaxSafeInt int64 = 9007199254740991

type reminderEncodedPendingCursor struct {
	V  int    `json:"v"`
	S  string `json:"s"`
	G  string `json:"g,omitempty"`
	P  int    `json:"p"`
	T  int64  `json:"t"`
	C  int64  `json:"c"`
	ID string `json:"id"`
}

type reminderEncodedDoneCursor struct {
	V  int    `json:"v"`
	S  string `json:"s"`
	D  int64  `json:"d"`
	ID string `json:"id"`
}

type reminderDecodedCursor struct {
	Scope     string
	Group     string
	Pinned    int
	SortAt    int64
	CreatedAt int64
	DoneAt    int64
	ID        string
}

func reminderInvalidCursorError() *apperr.Error {
	return apperr.BadRequestCode("分页游标无效，请刷新后重试", "INVALID_CURSOR")
}

func reminderCursorMismatchError(detail string) *apperr.Error {
	return apperr.BadRequestCode(detail, "INVALID_CURSOR")
}

func reminderEncodePendingCursor(group string, pinned int, sortAt, createdAt int64, id string) (string, error) {
	raw, err := json.Marshal(reminderEncodedPendingCursor{
		V:  1,
		S:  "pending",
		G:  group,
		P:  pinned,
		T:  sortAt,
		C:  createdAt,
		ID: id,
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func reminderEncodeDoneCursor(doneAt int64, id string) (string, error) {
	raw, err := json.Marshal(reminderEncodedDoneCursor{
		V:  1,
		S:  "done",
		D:  doneAt,
		ID: id,
	})
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func reminderCursorSafeInt(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || math.Trunc(f) != f || f < 0 || f > float64(reminderMaxSafeInt) {
		return 0, false
	}
	return int64(f), true
}

func reminderDecodeCursor(raw string) (*reminderDecodedCursor, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		// Node's base64url decoder tolerates padding; accept padded input too.
		decoded, err = base64.URLEncoding.DecodeString(raw)
		if err != nil {
			return nil, reminderInvalidCursorError()
		}
	}
	var value map[string]any
	if err := json.Unmarshal(decoded, &value); err != nil || value == nil {
		return nil, reminderInvalidCursorError()
	}

	vRaw, ok := value["v"].(float64)
	if !ok || vRaw != 1 {
		return nil, reminderInvalidCursorError()
	}
	idRaw, ok := value["id"].(string)
	if !ok || jsLength(idRaw) == 0 || jsLength(idRaw) > 64 {
		return nil, reminderInvalidCursorError()
	}
	scope, ok := value["s"].(string)
	if !ok {
		return nil, reminderInvalidCursorError()
	}

	switch scope {
	case "pending":
		pRaw, ok := value["p"].(float64)
		if !ok || (pRaw != 0 && pRaw != 1) {
			return nil, reminderInvalidCursorError()
		}
		t, ok := reminderCursorSafeInt(value["t"])
		if !ok {
			return nil, reminderInvalidCursorError()
		}
		c, ok := reminderCursorSafeInt(value["c"])
		if !ok {
			return nil, reminderInvalidCursorError()
		}
		group := ""
		if gRaw, exists := value["g"]; exists {
			g, ok := gRaw.(string)
			if !ok || (g != "due" && g != "plain") {
				return nil, reminderInvalidCursorError()
			}
			group = g
		}
		return &reminderDecodedCursor{
			Scope:     "pending",
			Group:     group,
			Pinned:    int(pRaw),
			SortAt:    t,
			CreatedAt: c,
			ID:        idRaw,
		}, nil
	case "done":
		d, ok := reminderCursorSafeInt(value["d"])
		if !ok {
			return nil, reminderInvalidCursorError()
		}
		return &reminderDecodedCursor{
			Scope:  "done",
			DoneAt: d,
			ID:     idRaw,
		}, nil
	default:
		return nil, reminderInvalidCursorError()
	}
}
