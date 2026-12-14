package main

import "testing"

func TestP95(t *testing.T) {
	tests := []struct {
		in   []int64
		want int64
	}{
		{nil, 0},
		{[]int64{42}, 42},
		{[]int64{5, 1, 3, 2, 4}, 5},
		{[]int64{10, 20}, 20},
		{[]int64{100, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}, 19},
	}
	for _, tt := range tests {
		if got := p95(tt.in); got != tt.want {
			t.Errorf("p95(%v) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

func TestP95DoesNotSortInput(t *testing.T) {
	in := []int64{3, 1, 2}
	p95(in)
	if in[0] != 3 {
		t.Fatalf("input was mutated: %v", in)
	}
}

func TestAverageAndMax(t *testing.T) {
	if got := average([]int64{1, 2, 3, 4}); got != 2 {
		t.Errorf("average = %d, want 2", got)
	}
	if got := maxOf([]int64{4, 9, 2}); got != 9 {
		t.Errorf("max = %d, want 9", got)
	}
	if average(nil) != 0 || maxOf(nil) != 0 {
		t.Error("empty slices must return 0")
	}
}
