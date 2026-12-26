// Package sentineltest finds what a restricted study would show: it fills every
// text of a report with a sentinel and says which ones still have it after the
// report was concealed. A new field is filled too, so nobody has to remember it.
package sentineltest

import (
	"reflect"
	"slices"
	"strings"

	"github.com/colligo-go/colligo/secret"
)

// Text is the sentinel (CONFIDENTIALITY.md §6).
const Text = "COLLIGO_CANARY_7f3a9c21"

// Fill puts the sentinel in every exported text that v points to, with one
// element in each list, and a restricted name in each secret.Name.
func Fill(v any) { fill(reflect.ValueOf(v).Elem()) }

func fill(v reflect.Value) {
	if v.Type() == reflect.TypeFor[secret.Name]() {
		v.Set(reflect.ValueOf(secret.RestrictedName(Text, "opaque")))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(Text)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fill(v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fill(v.Index(0))
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				fill(v.Field(i))
			}
		}
	}
}

// Left are the fields below v that still have the sentinel, as Type.Field.
func Left(v any) []string {
	var out []string
	left(reflect.ValueOf(v), "", &out)
	slices.Sort(out)
	return slices.Compact(out)
}

func left(v reflect.Value, field string, out *[]string) {
	switch v.Kind() {
	case reflect.String:
		if strings.Contains(v.String(), Text) {
			*out = append(*out, field)
		}
	case reflect.Pointer:
		if !v.IsNil() {
			left(v.Elem(), field, out)
		}
	case reflect.Slice:
		for i := range v.Len() {
			left(v.Index(i), field, out)
		}
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[secret.Name]() {
			return
		}
		for i := range v.NumField() {
			left(v.Field(i), v.Type().Name()+"."+v.Type().Field(i).Name, out)
		}
	}
}
