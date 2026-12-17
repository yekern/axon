package util

import (
	"reflect"
	"testing"
)

func TestSliceSearchAndUnique(t *testing.T) {
	nums := []int{1, 2, 3, 2}
	if !Contains(nums, 3) || Contains(nums, 9) {
		t.Fatal("Contains mismatch")
	}
	if IndexOf(nums, 2) != 1 || IndexOf(nums, 9) != -1 {
		t.Fatal("IndexOf mismatch")
	}
	if got := Unique(nums); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("Unique = %#v", got)
	}
	if !reflect.DeepEqual(nums, []int{1, 2, 3, 2}) {
		t.Fatalf("Unique mutated input: %#v", nums)
	}
	if got := Unique([]string(nil)); got == nil || len(got) != 0 {
		t.Fatalf("Unique(nil) = %#v", got)
	}
}

func TestSliceTransform(t *testing.T) {
	nums := []int{1, 2, 3, 4}
	evens := Filter(nums, func(n int) bool { return n%2 == 0 })
	if !reflect.DeepEqual(evens, []int{2, 4}) {
		t.Fatalf("Filter = %#v", evens)
	}
	doubled := Map(nums, func(n int) string { return ToString(n * 2) })
	if !reflect.DeepEqual(doubled, []string{"2", "4", "6", "8"}) {
		t.Fatalf("Map = %#v", doubled)
	}
	sum := Reduce(nums, 0, func(acc, n int) int { return acc + n })
	if sum != 10 {
		t.Fatalf("Reduce = %d", sum)
	}
	rev := Reverse(nums)
	if !reflect.DeepEqual(rev, []int{4, 3, 2, 1}) {
		t.Fatalf("Reverse = %#v", rev)
	}
	if !reflect.DeepEqual(nums, []int{1, 2, 3, 4}) {
		t.Fatalf("Reverse mutated input: %#v", nums)
	}
	if got := Reverse[int](nil); len(got) != 0 {
		t.Fatalf("Reverse(nil) = %#v", got)
	}
}

func TestSliceChunkConcatAndSetOps(t *testing.T) {
	nums := []int{1, 2, 3, 4, 5}
	chunks := Chunk(nums, 2)
	if !reflect.DeepEqual(chunks, [][]int{{1, 2}, {3, 4}, {5}}) {
		t.Fatalf("Chunk = %#v", chunks)
	}
	chunks[0][0] = 99
	if nums[0] != 1 {
		t.Fatal("Chunk share backing array with input")
	}
	if got := Chunk(nums, 0); len(got) != 0 {
		t.Fatalf("Chunk size 0 = %#v", got)
	}
	if got := Chunk[int](nil, 2); len(got) != 0 {
		t.Fatalf("Chunk nil = %#v", got)
	}
	if got := Chunk([]int{1, 2}, int(^uint(0)>>1)); len(got) != 1 || len(got[0]) != 2 {
		t.Fatalf("Chunk MaxInt = %#v", got)
	}
	if got := Concat([]int{1}, nil, []int{2, 3}); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("Concat = %#v", got)
	}
	a := []int{1, 2, 3, 2, 4}
	b := []int{2, 5}
	if got := Difference(a, b); !reflect.DeepEqual(got, []int{1, 3, 4}) {
		t.Fatalf("Difference = %#v", got)
	}
	if got := Intersection(a, b); !reflect.DeepEqual(got, []int{2, 2}) {
		t.Fatalf("Intersection = %#v", got)
	}
	if !Any(nums, func(n int) bool { return n == 5 }) || Any(nums, func(n int) bool { return n > 9 }) {
		t.Fatal("Any mismatch")
	}
	if !All(nums, func(n int) bool { return n > 0 }) || All(nums, func(n int) bool { return n < 5 }) {
		t.Fatal("All mismatch")
	}
	if !All([]int{}, func(int) bool { return false }) {
		t.Fatal("All(empty) should be true")
	}
	if got, ok := Find(nums, func(n int) bool { return n%2 == 0 }); !ok || got != 2 {
		t.Fatalf("Find = %d, %v", got, ok)
	}
	if got, ok := Find(nums, func(n int) bool { return n > 100 }); ok || got != 0 {
		t.Fatalf("Find none = %d, %v", got, ok)
	}
}
