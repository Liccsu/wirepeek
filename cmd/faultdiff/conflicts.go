package main

import "slices"

// Only explicit same decisions can form a group. Candidates and unverified
// pairs are evidence for comparison, never edges in the review graph.
type appliedReviews struct {
	Same     [][]int  `json:"sameGroups"`
	Separate [][2]int `json:"separatePairs"`
	Withheld [][]int  `json:"withheldGroups"`
}

type decisions [maxCases + 1][maxCases + 1]string

// Breadth-first traversal in case order makes the shortest explanation
// independent of the order in which the reviewer supplied the files.
func (d *decisions) parents(start int) [maxCases + 1]int {
	var parent [maxCases + 1]int
	parent[start] = start
	queue := []int{start}
	for i := 0; i < len(queue); i++ {
		for next, decision := range d[queue[i]] {
			if decision == "same" && parent[next] == 0 {
				parent[next] = queue[i]
				queue = append(queue, next)
			}
		}
	}
	return parent
}

func (r *groupReport) resolveReviews(apply bool) {
	r.Applied = nil
	r.Disagreements, r.Conflicts = [][2]int{}, [][]int{}
	if len(r.Reviews) == 0 {
		return
	}
	// Zero means insufficient evidence, not a different signature.
	var automatic [maxCases + 1]int
	for _, group := range r.Candidates {
		for _, member := range group {
			automatic[member] = group[0]
		}
	}
	for _, member := range r.Singletons {
		automatic[member] = member
	}
	var edges decisions
	for _, entry := range r.Reviews {
		a, b := entry.Before, entry.After
		edges[a][b], edges[b][a] = entry.Decision, entry.Decision
	}

	var components [][]int
	var root [maxCases + 1]int
	var blocked [maxCases + 1]bool
	result := appliedReviews{Same: [][]int{}, Separate: [][2]int{}, Withheld: [][]int{}}
	for a := 1; a <= len(r.Cases); a++ {
		parent := edges.parents(a)
		if root[a] == 0 {
			var members []int
			for n, prev := range parent {
				if prev != 0 {
					root[n] = a
					members = append(members, n)
				}
			}
			if len(members) > 1 {
				components = append(components, members)
			}
		}
		for b := a + 1; b <= len(r.Cases); b++ {
			decision := edges[a][b]
			if decision == "" {
				continue
			}
			if automatic[a] != 0 && automatic[b] != 0 && (automatic[a] == automatic[b]) != (decision == "same") {
				r.Disagreements = append(r.Disagreements, [2]int{a, b})
			}
			if decision != "separate" {
				continue
			}
			if parent[b] == 0 {
				result.Separate = append(result.Separate, [2]int{a, b})
				continue
			}
			blocked[root[a]] = true
			path := []int{b}
			for n := b; n != a; {
				n = parent[n]
				path = append(path, n)
			}
			slices.Reverse(path)
			r.Conflicts = append(r.Conflicts, path)
		}
	}
	if !apply {
		return
	}
	for _, members := range components {
		if blocked[members[0]] {
			result.Withheld = append(result.Withheld, members)
		} else {
			result.Same = append(result.Same, members)
		}
	}
	r.Applied = &result
}
