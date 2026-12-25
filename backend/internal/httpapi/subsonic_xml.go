package httpapi

import (
	"reflect"
	"sort"
	"strings"
)

const subsonicXMLNamespace = "http://subsonic.org/restapi"

type subsonicXMLField struct {
	name  string
	value any
}

func subsonicEnvelopeXML(env map[string]any) string {
	fields := make([]subsonicXMLField, 0, len(env)+1)
	fields = append(fields, subsonicXMLField{name: "xmlns", value: subsonicXMLNamespace})
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fields = append(fields, subsonicXMLField{name: key, value: env[key]})
	}
	return subsonicXMLElement("subsonic-response", fields)
}

func subsonicXMLIsContainer(value any) bool {
	if value == nil {
		return false
	}
	kind := reflect.ValueOf(value).Kind()
	return kind == reflect.Map || kind == reflect.Slice || kind == reflect.Array
}

func subsonicXMLMapFields(value any) []subsonicXMLField {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || rv.Kind() != reflect.Map {
		return nil
	}
	keys := rv.MapKeys()
	names := make([]string, 0, len(keys))
	for _, key := range keys {
		if key.Kind() == reflect.String {
			names = append(names, key.String())
		}
	}
	sort.Strings(names)
	fields := make([]subsonicXMLField, 0, len(names))
	for _, name := range names {
		var keyValue reflect.Value
		for _, key := range keys {
			if key.Kind() == reflect.String && key.String() == name {
				keyValue = key
				break
			}
		}
		if !keyValue.IsValid() {
			continue
		}
		fields = append(fields, subsonicXMLField{name: name, value: rv.MapIndex(keyValue).Interface()})
	}
	return fields
}

func subsonicXMLSliceItems(value any) []any {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return nil
	}
	items := make([]any, 0, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		items = append(items, rv.Index(i).Interface())
	}
	return items
}

func subsonicXMLElement(name string, fields []subsonicXMLField) string {
	var attrs strings.Builder
	var children strings.Builder
	var text strings.Builder
	hasText := false
	for _, field := range fields {
		value := field.value
		if value == nil {
			continue
		}
		if !subsonicXMLIsContainer(value) {
			attrs.WriteByte(' ')
			attrs.WriteString(field.name)
			attrs.WriteString(`="`)
			attrs.WriteString(subsonicXMLEscape(subsonicFormatAny(value)))
			attrs.WriteByte('"')
			continue
		}
		kind := reflect.ValueOf(value).Kind()
		if kind == reflect.Map {
			children.WriteString(subsonicXMLElement(field.name, subsonicXMLMapFields(value)))
			continue
		}
		for _, item := range subsonicXMLSliceItems(value) {
			if item == nil {
				continue
			}
			if subsonicXMLIsContainer(item) && reflect.ValueOf(item).Kind() == reflect.Map {
				children.WriteString(subsonicXMLElement(field.name, subsonicXMLMapFields(item)))
				continue
			}
			hasText = true
			text.WriteString(subsonicXMLEscape(subsonicFormatAny(item)))
		}
	}
	if children.Len() > 0 {
		return "<" + name + attrs.String() + ">" + children.String() + "</" + name + ">"
	}
	if hasText {
		return "<" + name + attrs.String() + ">" + text.String() + "</" + name + ">"
	}
	return "<" + name + attrs.String() + "/>"
}

func subsonicXMLEscape(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
	)
	return replacer.Replace(value)
}
