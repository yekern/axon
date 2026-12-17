// Package value provides deep-copy helpers for in-process cache backends. It
// must not import the public cache facade.
package value

import "reflect"

const cloneDepthLimit = 64

// Clone deep-copies mutable composites so in-process backends match the value
// isolation of serialized redis/database backends.
func Clone(v any) any {
	if v == nil {
		return nil
	}
	return cloneReflect(reflect.ValueOf(v), 0).Interface()
}

func cloneReflect(v reflect.Value, depth int) reflect.Value {
	if !v.IsValid() || depth > cloneDepthLimit {
		return v
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		elem := cloneReflect(v.Elem(), depth+1)
		out := reflect.New(v.Type()).Elem()
		if elem.IsValid() && elem.Type().AssignableTo(v.Type()) {
			out.Set(elem)
			return out
		}
		if elem.IsValid() && elem.Type().Implements(v.Type()) {
			out.Set(elem)
		}
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		elem := cloneReflect(v.Elem(), depth+1)
		if !elem.IsValid() || elem.Type() != v.Type().Elem() {
			return v
		}
		p := reflect.New(v.Type().Elem())
		p.Elem().Set(elem)
		return p
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			key := cloneReflect(iter.Key(), depth+1)
			if !key.IsValid() || !key.Type().AssignableTo(v.Type().Key()) {
				key = iter.Key()
			}
			val := cloneReflect(iter.Value(), depth+1)
			if !val.IsValid() || !val.Type().AssignableTo(v.Type().Elem()) {
				val = iter.Value()
			}
			out.SetMapIndex(key, val)
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			elem := cloneReflect(v.Index(i), depth+1)
			if elem.IsValid() && elem.Type().AssignableTo(v.Type().Elem()) {
				out.Index(i).Set(elem)
			} else {
				out.Index(i).Set(v.Index(i))
			}
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			elem := cloneReflect(v.Index(i), depth+1)
			if elem.IsValid() && elem.Type().AssignableTo(v.Type().Elem()) {
				out.Index(i).Set(elem)
			} else {
				out.Index(i).Set(v.Index(i))
			}
		}
		return out
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath != "" {
				return v
			}
		}
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.NumField(); i++ {
			elem := cloneReflect(v.Field(i), depth+1)
			if elem.IsValid() && elem.Type().AssignableTo(v.Type().Field(i).Type) {
				out.Field(i).Set(elem)
			} else {
				out.Field(i).Set(v.Field(i))
			}
		}
		return out
	default:
		return v
	}
}
