package util

// Contains reports whether items contains target.
func Contains[T comparable](items []T, target T) bool {
	return IndexOf(items, target) >= 0
}

// IndexOf returns the first index of target in items, or -1.
func IndexOf[T comparable](items []T, target T) int {
	for i, item := range items {
		if item == target {
			return i
		}
	}
	return -1
}

// Unique returns items with duplicate values removed, preserving first-seen
// order. The input slice is not modified.
func Unique[T comparable](items []T) []T {
	out := make([]T, 0, len(items))
	seen := make(map[T]struct{}, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// Filter returns a new slice containing items for which keep returns true.
func Filter[T any](items []T, keep func(T) bool) []T {
	out := make([]T, 0, len(items))
	for _, item := range items {
		if keep(item) {
			out = append(out, item)
		}
	}
	return out
}

// Map applies fn to every item and returns the results in order.
func Map[T any, U any](items []T, fn func(T) U) []U {
	out := make([]U, len(items))
	for i, item := range items {
		out[i] = fn(item)
	}
	return out
}

// Reduce folds items from left to right starting at initial.
func Reduce[T any, A any](items []T, initial A, fn func(A, T) A) A {
	acc := initial
	for _, item := range items {
		acc = fn(acc, item)
	}
	return acc
}

// Reverse returns a reversed copy of items. The input slice is not modified.
func Reverse[T any](items []T) []T {
	out := make([]T, len(items))
	for i := range items {
		out[len(items)-1-i] = items[i]
	}
	return out
}

// Chunk splits items into consecutive chunks of at most size elements. A
// non-positive size returns an empty result. Chunks are copies and do not share
// the input's backing array.
func Chunk[T any](items []T, size int) [][]T {
	if size <= 0 || len(items) == 0 {
		return [][]T{}
	}
	// Compute the chunk count without overflowing when size is near MaxInt.
	out := make([][]T, 0, (len(items)-1)/size+1)
	for start := 0; start < len(items); start += size {
		end := start + size
		if end > len(items) {
			end = len(items)
		}
		chunk := make([]T, end-start)
		copy(chunk, items[start:end])
		out = append(out, chunk)
	}
	return out
}

// Concat appends the given slices into a new slice in order.
func Concat[T any](slices ...[]T) []T {
	total := 0
	for _, s := range slices {
		total += len(s)
	}
	out := make([]T, 0, total)
	for _, s := range slices {
		out = append(out, s...)
	}
	return out
}

// Difference returns elements of a that are not present in b, preserving a's
// order (duplicates in a are preserved).
func Difference[T comparable](a, b []T) []T {
	blocked := make(map[T]struct{}, len(b))
	for _, item := range b {
		blocked[item] = struct{}{}
	}
	out := make([]T, 0, len(a))
	for _, item := range a {
		if _, ok := blocked[item]; !ok {
			out = append(out, item)
		}
	}
	return out
}

// Intersection returns elements of a that are present in b, preserving a's
// order (duplicates in a are preserved).
func Intersection[T comparable](a, b []T) []T {
	allowed := make(map[T]struct{}, len(b))
	for _, item := range b {
		allowed[item] = struct{}{}
	}
	out := make([]T, 0, len(a))
	for _, item := range a {
		if _, ok := allowed[item]; ok {
			out = append(out, item)
		}
	}
	return out
}

// Any reports whether predicate returns true for at least one item.
func Any[T any](items []T, predicate func(T) bool) bool {
	for _, item := range items {
		if predicate(item) {
			return true
		}
	}
	return false
}

// All reports whether predicate returns true for every item. It returns true
// for an empty slice.
func All[T any](items []T, predicate func(T) bool) bool {
	for _, item := range items {
		if !predicate(item) {
			return false
		}
	}
	return true
}

// Find returns the first item matching predicate and whether one was found.
func Find[T any](items []T, predicate func(T) bool) (T, bool) {
	var zero T
	for _, item := range items {
		if predicate(item) {
			return item, true
		}
	}
	return zero, false
}
