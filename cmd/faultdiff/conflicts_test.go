package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestReviewConflicts(t *testing.T) {
	r := groupReport{
		Cases:        make([]observation, 9),
		Candidates:   [][]int{{1, 2, 3}, {5, 6}},
		Singletons:   []int{4, 7},
		Insufficient: []int{8, 9},
		Reviews: []groupReview{
			{1, 2, "separate"}, {1, 3, "same"}, {3, 4, "same"}, {2, 4, "same"},
			{4, 8, "separate"}, {5, 6, "separate"}, {5, 7, "same"}, {7, 8, "same"},
		},
	}
	r.resolveReviews(true)
	if !reflect.DeepEqual(r.Disagreements, [][2]int{{1, 2}, {2, 4}, {3, 4}, {5, 6}, {5, 7}}) ||
		!reflect.DeepEqual(r.Conflicts, [][]int{{1, 3, 4, 2}}) {
		t.Fatal(r.Disagreements, r.Conflicts)
	}
	if r.Applied == nil || !reflect.DeepEqual(r.Applied.Withheld, [][]int{{1, 2, 3, 4}}) ||
		!reflect.DeepEqual(r.Applied.Same, [][]int{{5, 7, 8}}) || !reflect.DeepEqual(r.Applied.Separate, [][2]int{{4, 8}, {5, 6}}) {
		t.Fatal(r.Applied)
	}
	// Argument order changes the raw ledger, never the interpretation.
	reordered := r
	reordered.Reviews = slices.Clone(r.Reviews)
	slices.Reverse(reordered.Reviews)
	reordered.resolveReviews(true)
	if !reflect.DeepEqual(r.Applied, reordered.Applied) || !reflect.DeepEqual(r.Conflicts, reordered.Conflicts) ||
		!reflect.DeepEqual(r.Disagreements, reordered.Disagreements) || reordered.Reviews[0].Before != 7 {
		t.Fatal(reordered)
	}
}

func TestReviewPathOrder(t *testing.T) {
	r := groupReport{Cases: make([]observation, 6), Reviews: []groupReview{
		{1, 2, "separate"}, {1, 6, "same"}, {2, 6, "same"}, {1, 5, "same"}, {2, 5, "same"},
		{1, 3, "same"}, {3, 4, "same"}, {2, 4, "same"}, {5, 6, "separate"},
	}}
	r.resolveReviews(true)
	if !reflect.DeepEqual(r.Conflicts, [][]int{{1, 5, 2}, {5, 1, 6}}) ||
		!reflect.DeepEqual(r.Applied.Withheld, [][]int{{1, 2, 3, 4, 5, 6}}) || len(r.Applied.Same)+len(r.Applied.Separate) != 0 {
		t.Fatal(r)
	}
}

func TestApplyReviewCLI(t *testing.T) {
	a, x := inputs(t, 0x1000, "PC=0x1004", "HardFault", buildLabel)
	b, y := inputs(t, 0x2000, "PC=0x2004", "HardFault", buildLabel)
	c, z := inputs(t, 0x3000, "PC=0x3004", "HardFault", buildLabel)
	path := filepath.Join(t.TempDir(), "split.json")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"-before", a, "-before-elf", x, "-after", b, "-after-elf", y, "-decision", "separate", "-save-review", path}, &out); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	group := func(flags ...string) groupReport {
		t.Helper()
		out.Reset()
		args := append([]string{"group"}, flags...)
		if err := run(t.Context(), append(args, "--", a, x, b, y, c, z), &out); err != nil {
			t.Fatal(err)
		}
		var r groupReport
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || !reflect.DeepEqual(r.Candidates, [][]int{{1, 2, 3}}) {
			t.Fatal(err, out.String())
		}
		return r
	}
	if r := group(); r.Applied != nil || len(r.Conflicts)+len(r.Disagreements) != 0 {
		t.Fatal(r)
	}
	if r := group("-review", path); r.Applied != nil || !reflect.DeepEqual(r.Disagreements, [][2]int{{1, 2}}) {
		t.Fatal(r)
	}
	r := group("-apply-reviews", "-review", path)
	if r.Applied == nil || len(r.Applied.Same)+len(r.Applied.Withheld) != 0 || !reflect.DeepEqual(r.Applied.Separate, [][2]int{{1, 2}}) ||
		!reflect.DeepEqual(r.Reviews, []groupReview{{1, 2, "separate"}}) {
		t.Fatal(r)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, raw) {
		t.Fatal("review changed", err)
	}
	out.Reset()
	if err := run(t.Context(), []string{"group", "-apply-reviews", a, x, b, y}, &out); err == nil || out.Len() != 0 {
		t.Fatal("applied without a review")
	}
}
