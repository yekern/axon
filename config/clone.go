package config

import (
	"reflect"
	"sync"
)

var cloneTypeCache sync.Map // reflect.Type -> bool

// typeNeedsClone reports whether values of t may contain mutable references
// (maps, slices, pointers or interfaces). Sections whose types are pure value
// scalars skip cloning on the hot read path.
func typeNeedsClone(t reflect.Type) bool {
	if t == nil {
		return false
	}
	if v, ok := cloneTypeCache.Load(t); ok {
		return v.(bool)
	}
	res := typeNeedsCloneVisit(t, map[reflect.Type]bool{})
	cloneTypeCache.Store(t, res)
	return res
}

func typeNeedsCloneVisit(t reflect.Type, seen map[reflect.Type]bool) bool {
	if t == nil || seen[t] {
		return false
	}
	seen[t] = true
	switch t.Kind() {
	case reflect.Map, reflect.Slice, reflect.Pointer, reflect.Interface:
		return true
	case reflect.Array:
		return typeNeedsCloneVisit(t.Elem(), seen)
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if typeNeedsCloneVisit(t.Field(i).Type, seen) {
				return true
			}
		}
	}
	return false
}

// cloneValue deep-copies mutable reference graphs while preserving scalar
// values. It is used at section Get/Set/SetTemp/Watch boundaries so callers
// cannot mutate atomically published snapshots. Recursion is depth-bounded so
// adversarial self-referential values cannot exhaust the stack.
func cloneValue(v any) any {
	if v == nil {
		return nil
	}
	rv := reflect.ValueOf(v)
	if !typeNeedsClone(rv.Type()) {
		return v
	}
	return cloneReflect(rv, 0).Interface()
}

func cloneReflect(v reflect.Value, depth int) reflect.Value {
	if !v.IsValid() || depth > 32 {
		return v
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		elem := cloneReflect(v.Elem(), depth+1)
		out := reflect.New(v.Type()).Elem()
		out.Set(elem)
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(cloneReflect(v.Elem(), depth+1))
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneReflect(v.Index(i), depth+1))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(cloneReflect(v.Index(i), depth+1))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(cloneReflect(iter.Key(), depth+1), cloneReflect(iter.Value(), depth+1))
		}
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			field := out.Field(i)
			if field.CanSet() && typeNeedsClone(v.Type().Field(i).Type) {
				field.Set(cloneReflect(v.Field(i), depth+1))
			}
		}
		return out
	default:
		return v
	}
}
