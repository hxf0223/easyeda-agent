package schreview

import (
	"sort"
)

var (
	pinSuppressionOrder = []string{
		"R046", "R048", "R006", "R015", "R011", "R027", "R028",
		"R034", "R036", "R042", "R008", "R010", "R002",
	}
	netSuppressionOrder = []string{"R005", "R004", "R001"}
)

func indexIn(slice []string, item string) int {
	for i, s := range slice {
		if s == item {
			return i
		}
	}
	return -1
}

// suppressFindings marks lower-priority rules on the same pin/net subject as suppressed.
func suppressFindings(findings []Finding) int {
	suppressed := 0
	for _, group := range [][]string{pinSuppressionOrder, netSuppressionOrder} {
		claimed := map[string]string{}
		indices := make([]int, len(findings))
		for i := range findings {
			indices[i] = i
		}
		sort.SliceStable(indices, func(i, j int) bool {
			return indexIn(group, findings[indices[i]].RuleID) < indexIn(group, findings[indices[j]].RuleID)
		})
		for _, idx := range indices {
			f := &findings[idx]
			if indexIn(group, f.RuleID) < 0 {
				continue
			}
			if len(f.subjects) == 0 {
				continue
			}
			hit := false
			for _, s := range f.subjects {
				if _, ok := claimed[s]; ok {
					hit = true
					break
				}
			}
			if hit {
				f.suppressed = true
				suppressed++
			} else {
				for _, s := range f.subjects {
					claimed[s] = f.RuleID
				}
			}
		}
	}
	return suppressed
}
