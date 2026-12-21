package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
)

const maxCases = 16

type groupReview struct {
	Before   int    `json:"before"`
	After    int    `json:"after"`
	Decision string `json:"decision"`
}

// All references are one-based positions in Cases, never log or trigger IDs.
type groupReport struct {
	Cases        []observation `json:"cases"`
	Candidates   [][]int       `json:"candidates"`
	Unverified   [][2]int      `json:"unverifiedPairs"`
	Singletons   []int         `json:"singletons"`
	Insufficient []int         `json:"insufficient"`
	Reviews      []groupReview `json:"reviews"`

	Disagreements [][2]int        `json:"reviewDisagreements"`
	Conflicts     [][]int         `json:"reviewConflicts"`
	Applied       *appliedReviews `json:"appliedReviews,omitempty"`
}

func runGroup(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("faultdiff group", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	apply := flags.Bool("apply-reviews", false, "")
	var paths []string
	flags.Func("review", "", func(path string) error {
		if path == "" || len(paths) >= maxCases*(maxCases-1)/2 {
			return errReview
		}
		paths = append(paths, path)
		return nil
	})
	if flags.Parse(args) != nil || flags.NArg() < 4 || flags.NArg() > 2*maxCases || flags.NArg()%2 != 0 {
		return errors.New("用法 faultdiff group [-review note.json]... [-apply-reviews] -- a.json a.elf b.json b.axf ...（2 至 16 对）")
	}
	if *apply && len(paths) == 0 {
		return errors.New("-apply-reviews 至少需要一份 -review 复核记录")
	}
	var report groupReport
	positions := make(map[reviewKey]int)
	seen := make(map[string]int)
	for i := 0; i < flags.NArg(); i += 2 {
		n := i/2 + 1
		file, image := flags.Arg(i), flags.Arg(i+1)
		o, err := inspect(ctx, file, image, 0)
		if err == nil {
			err = o.ensureFingerprint(ctx, image)
		}
		if err != nil {
			return fmt.Errorf("第 %d 份故障读取失败，%w", n, err)
		}
		if prior := seen[o.Snapshot]; prior != 0 {
			return fmt.Errorf("第 %d 和第 %d 份快照内容相同，请勿重复计入", prior, n)
		}
		seen[o.Snapshot] = n
		positions[reviewKey{o.Snapshot, o.Firmware}] = n
		report.Cases = append(report.Cases, o)
	}
	report.classify()

	// Keep direct decisions in input order, separate from derived groups.
	report.Reviews = []groupReview{}
	reviewed := make(map[[2]int]bool)
	for i, path := range paths {
		r, err := loadReview(ctx, path)
		if err != nil {
			return fmt.Errorf("第 %d 份复核记录读取失败，%w", i+1, err)
		}
		a, b := positions[r.Before], positions[r.After]
		pair := [2]int{a, b}
		if a == 0 || a >= b || reviewed[pair] {
			return fmt.Errorf("第 %d 份复核记录重复或不匹配，%w", i+1, errReview)
		}
		reviewed[pair] = true
		report.Reviews = append(report.Reviews, groupReview{a, b, r.Decision})
	}
	report.resolveReviews(*apply)
	if err := ctx.Err(); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(report)
}

func (r *groupReport) classify() {
	type signature struct {
		rule, function string
		offset         uint32
	}
	// Keep the order of first appearance even for interleaved groups.
	var buckets [][]int
	index := make(map[signature]int)
	r.Candidates, r.Singletons, r.Insufficient = [][]int{}, []int{}, []int{}
	r.Unverified = [][2]int{}
	// A missing Build ID may suggest a pair to inspect, but must never
	// bridge two verified groups or upgrade another unverified case.
	prior := make(map[signature][]int)
	for i, o := range r.Cases {
		if o.Status != "matched" || o.Offset == nil || (o.Build != "equal" && o.Build != "unknown") {
			r.Insufficient = append(r.Insufficient, i+1)
			continue
		}
		key := signature{o.Rule, o.Function, *o.Offset}
		for _, n := range prior[key] {
			if o.Build == "unknown" || r.Cases[n-1].Build == "unknown" {
				r.Unverified = append(r.Unverified, [2]int{n, i + 1})
			}
		}
		prior[key] = append(prior[key], i+1)
		if o.Build == "unknown" {
			r.Insufficient = append(r.Insufficient, i+1)
			continue
		}
		j, ok := index[key]
		if !ok {
			j = len(buckets)
			index[key] = j
			buckets = append(buckets, nil)
		}
		buckets[j] = append(buckets[j], i+1)
	}
	for _, members := range buckets {
		if len(members) == 1 {
			r.Singletons = append(r.Singletons, members[0])
		} else {
			r.Candidates = append(r.Candidates, members)
		}
	}
}
