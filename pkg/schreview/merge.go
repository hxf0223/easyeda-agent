package schreview

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MergeOptions controls AI review evidence verification and merging.
type MergeOptions struct {
	Lang        string
	AIDir       string
	Scope       string
	MaxFindings int
	MaxQuestions int
	NoAI        bool
	Full        bool
	FailPartial bool
}

// MergeResult is the merged output saved to findings.final.json.
type MergeResult struct {
	SchemaVersion string         `json:"schemaVersion"`
	Mode          string         `json:"mode"`
	Lang          string         `json:"lang"`
	Source        SourceMeta     `json:"source"`
	Stats         ModelStats     `json:"stats"`
	Findings      []Finding      `json:"findings"`
	OpenQuestions []OpenQuestion `json:"openQuestions"`
	Coverage      Coverage       `json:"coverage"`
	Warnings      []string       `json:"warnings,omitempty"`
}

type rawAIFile struct {
	Findings      []Finding `json:"findings"`
	OpenQuestions []any     `json:"open_questions"`
}

// MergeFindings validates AI outputs against model/DRC/BOM evidence, merges enhancements,
// enforces non-truncation for P0/P1/AI findings, and guards against fake-complete reports.
func MergeFindings(model *Model, lint LintResult, manifest *PacketManifest, opts MergeOptions) (MergeResult, error) {
	lang := opts.Lang
	if lang == "" {
		lang = "zh"
	}
	accepted, rejected, aiQuestions, sawAIInput := readAndValidateAI(opts.AIDir, model)

	// If AI input files existed with findings/errors and zero findings or questions survived, fail merge (exit 5).
	if sawAIInput && len(accepted) == 0 && len(aiQuestions) == 0 && len(rejected) > 0 {
		cov := lint.Coverage
		cov.AIRejected = rejected
		cov.Partial = true
		cov.PartialReasons = append(cov.PartialReasons, fmt.Sprintf("全部 AI 结论无效（拒绝 %d 条）", len(rejected)))
		return MergeResult{
			SchemaVersion: "1.0",
			Mode:          lint.Mode,
			Lang:          lang,
			Source:        model.Source,
			Stats:         model.Stats,
			Findings:      lint.Findings,
			OpenQuestions: lint.OpenQuestions,
			Coverage:      cov,
			Warnings:      model.Warnings,
		}, fmt.Errorf("%w: all %d AI finding(s) rejected", ErrMergeFailed, len(rejected))
	}

	final := make([]Finding, 0, len(lint.Findings)+len(accepted))
	for _, f := range lint.Findings {
		cp := f
		cp.Source = "rule"
		if cp.FindingKey == "" {
			cp.FindingKey = ComputeFindingKey(cp)
		}
		MaterializeFinding(&cp, lang)
		final = append(final, cp)
	}

	for _, ai := range accepted {
		if ai.EnhancesRuleFindingID != "" {
			targetIdx := -1
			for i := range final {
				if final[i].FindingKey != "" && final[i].FindingKey == ai.EnhancesRuleFindingID {
					targetIdx = i
					break
				}
			}
			if targetIdx < 0 {
				for i := range final {
					if final[i].ID == ai.EnhancesRuleFindingID {
						targetIdx = i
						break
					}
				}
			}
			if targetIdx >= 0 {
				attachAIEnhancement(&final[targetIdx], ai)
				continue
			}
		}
		dupIdx := -1
		for i := range final {
			if areFindingsDuplicate(final[i], ai) {
				dupIdx = i
				break
			}
		}
		if dupIdx >= 0 {
			// Independent higher-severity AI finding (e.g. AI P0 vs rule P2) must NEVER be swallowed.
			if SeverityRank(ai.Severity) >= SeverityRank(final[dupIdx].Severity) {
				attachAIEnhancement(&final[dupIdx], ai)
				continue
			}
		}
		ai.FindingKey = ComputeFindingKey(ai)
		final = append(final, ai)
	}

	// Scope filter.
	var scoped []Finding
	for _, f := range final {
		if findingMatchesScope(f, opts.Scope, model) {
			scoped = append(scoped, f)
		}
	}
	sortFindings(scoped)

	// Noise-first truncation: P0/P1, standalone AI, and AI-enhanced entries are NEVER dropped.
	var protected, droppable []Finding
	for _, f := range scoped {
		if isProtectedFinding(f) {
			protected = append(protected, f)
		} else {
			droppable = append(droppable, f)
		}
	}
	maxFindings := opts.MaxFindings
	omitted := 0
	omittedByRule := map[string]int{}
	kept := append([]Finding(nil), protected...)
	if maxFindings <= 0 {
		kept = append(kept, droppable...)
	} else {
		budget := maxFindings - len(protected)
		if budget < 0 {
			budget = 0
		}
		sort.SliceStable(droppable, func(i, j int) bool {
			return noiseDropRank(droppable[i]) < noiseDropRank(droppable[j])
		})
		dropCount := len(droppable) - budget
		if dropCount < 0 {
			dropCount = 0
		}
		for i, f := range droppable {
			if i < dropCount {
				omitted++
				k := f.RuleID
				if k == "" {
					k = f.Source
				}
				omittedByRule[k]++
				continue
			}
			kept = append(kept, f)
		}
	}
	sortFindings(kept)
	for i := range kept {
		kept[i].ID = fmt.Sprintf("F-%03d", i+1)
		if kept[i].FindingKey == "" {
			kept[i].FindingKey = ComputeFindingKey(kept[i])
		}
	}

	// Merge open questions.
	maxQ := opts.MaxQuestions
	if maxQ <= 0 {
		maxQ = 15
	}
	allQ := append([]OpenQuestion(nil), lint.OpenQuestions...)
	allQ = append(allQ, aiQuestions...)
	allQ = dedupeQuestions(allQ)
	if len(allQ) > maxQ {
		allQ = allQ[:maxQ]
	}

	// Compute packet coverage.
	cov := lint.Coverage
	cov.AIRejected = rejected
	cov.OmittedFindings = omitted
	if omitted > 0 {
		keys := make([]string, 0, len(omittedByRule))
		for k := range omittedByRule {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s×%d", k, omittedByRule[k]))
		}
		cov.OmittedDetail = strings.Join(parts, ", ")
	}
	var pending []string
	reviewed := 0
	if manifest != nil {
		cov.PacketsTotal = manifest.Count
		for _, p := range manifest.Packets {
			if p.Status == "done" {
				reviewed++
			} else {
				pending = append(pending, p.PacketID)
			}
		}
		cov.PacketsReviewed = reviewed
		cov.PacketsPending = pending
	}
	if len(rejected) > 0 {
		cov.Partial = true
		cov.PartialReasons = append(cov.PartialReasons, fmt.Sprintf("AI 结果有 %d 条证据无效", len(rejected)))
	}
	if !opts.NoAI && len(pending) > 0 {
		cov.Partial = true
		cov.PartialReasons = append(cov.PartialReasons, fmt.Sprintf("尚有 %d 个 AI 包未完成", len(pending)))
	}
	if !opts.NoAI && manifest == nil && !sawAIInput && (opts.Full || opts.FailPartial) {
		cov.Partial = true
		cov.PartialReasons = append(cov.PartialReasons, "缺少 AI 包或 AI 审查结果")
	}

	res := MergeResult{
		SchemaVersion: "1.0",
		Mode:          lint.Mode,
		Lang:          lang,
		Source:        model.Source,
		Stats:         model.Stats,
		Findings:      kept,
		OpenQuestions: allQ,
		Coverage:      cov,
		Warnings:      model.Warnings,
	}
	if (opts.Full || opts.FailPartial) && !opts.NoAI && cov.Partial {
		return res, fmt.Errorf("%w: %s", ErrPartialCoverage, strings.Join(cov.PartialReasons, "; "))
	}
	return res, nil
}

func readAndValidateAI(aiDir string, model *Model) (accepted []Finding, rejected []RejectedAIFinding, questions []OpenQuestion, sawInput bool) {
	if strings.TrimSpace(aiDir) == "" {
		return nil, nil, nil, false
	}
	entries, err := os.ReadDir(aiDir)
	if err != nil {
		return nil, nil, nil, false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			continue
		}
		sawInput = true
		filePath := filepath.Join(aiDir, entry.Name())
		data, err := os.ReadFile(filePath)
		if err != nil {
			rejected = append(rejected, RejectedAIFinding{File: entry.Name(), Reason: "read error: " + err.Error()})
			continue
		}
		var list []Finding
		var raw rawAIFile
		if err := json.Unmarshal(data, &raw); err == nil {
			list = raw.Findings
			for _, q := range raw.OpenQuestions {
				switch x := q.(type) {
				case string:
					if strings.TrimSpace(x) != "" {
						questions = append(questions, OpenQuestion{Question: x, Source: "ai"})
					}
				case map[string]any:
					if qs, ok := x["question"].(string); ok && strings.TrimSpace(qs) != "" {
						questions = append(questions, OpenQuestion{Question: qs, Source: "ai"})
					}
				}
			}
		} else {
			var arr []Finding
			if err2 := json.Unmarshal(data, &arr); err2 != nil {
				rejected = append(rejected, RejectedAIFinding{File: entry.Name(), Reason: "invalid json: " + err.Error()})
				continue
			}
			list = arr
		}
		pktKey := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
		pktKey = strings.TrimPrefix(pktKey, "findings.ai.")
		for _, f := range list {
			f.Source = "ai"
			if f.PacketID == "" {
				f.PacketID = pktKey
			}
			if f.Severity == "" {
				f.Severity = "P2"
			}
			if f.Confidence == "" {
				f.Confidence = "medium"
			}
			if f.Category == "" {
				f.Category = "other"
			}
			if errs := validateFindingEvidence(f, model); len(errs) > 0 {
				rejected = append(rejected, RejectedAIFinding{
					ID:       f.ID,
					PacketID: f.PacketID,
					File:     entry.Name(),
					Title:    f.Title,
					Reason:   strings.Join(errs, "; "),
				})
				continue
			}
			accepted = append(accepted, f)
		}
	}
	attachFindingPages(accepted, model)
	return accepted, rejected, questions, sawInput
}

func validateFindingEvidence(f Finding, model *Model) []string {
	if len(f.Evidence) == 0 {
		return []string{"missing evidence"}
	}
	compByUID := map[string]Component{}
	compByDes := map[string]bool{}
	for _, c := range model.Components {
		compByUID[c.UID] = c
		if c.Designator != "" {
			compByDes[c.Designator] = true
		}
	}
	netSet := map[string]bool{}
	for _, n := range model.Nets {
		netSet[n.Name] = true
	}
	drcPrims := map[string]bool{}
	for _, d := range model.Drc {
		for _, p := range d.Primitives {
			if p.PrimitiveID != "" {
				drcPrims[p.PrimitiveID] = true
			}
		}
	}
	var errs []string
	for _, e := range f.Evidence {
		switch e.Kind {
		case "pin":
			comp, ok := compByUID[e.UID]
			if !ok {
				errs = append(errs, "unknown uid "+e.UID)
				continue
			}
			if e.Pin != "" {
				foundPin := false
				for _, p := range comp.Pins {
					if p.Number == e.Pin {
						foundPin = true
						break
					}
				}
				if !foundPin {
					errs = append(errs, fmt.Sprintf("unknown pin %s.%s", comp.Designator, e.Pin))
				}
			}
			if e.Net != "" && !netSet[e.Net] {
				errs = append(errs, "unknown net "+e.Net)
			}
		case "component":
			if _, ok := compByUID[e.UID]; !ok {
				errs = append(errs, "unknown uid "+e.UID)
			}
		case "net":
			if e.Net != "" && !netSet[e.Net] {
				errs = append(errs, "unknown net "+e.Net)
			}
		case "drc":
			if e.PrimitiveID != "" && !drcPrims[e.PrimitiveID] {
				errs = append(errs, "unknown DRC primitive "+e.PrimitiveID)
			}
		case "bom":
			if len(e.Designators) == 0 {
				errs = append(errs, "bom evidence missing designators")
			} else {
				hit := false
				for _, d := range e.Designators {
					if compByDes[d] {
						hit = true
						break
					}
				}
				if !hit {
					errs = append(errs, "bom evidence references unknown designator(s)")
				}
			}
		}
	}
	return errs
}

func attachAIEnhancement(target *Finding, ai Finding) {
	obs := ai.Observation
	if obs == "" {
		obs = ai.Title
	}
	target.AIEnhancements = append(target.AIEnhancements, AIEnhancement{
		ID:          ai.ID,
		PacketID:    ai.PacketID,
		Severity:    ai.Severity,
		Confidence:  ai.Confidence,
		Title:       ai.Title,
		Observation: obs,
		Impact:      ai.Impact,
		Suggestion:  ai.Suggestion,
		Evidence:    ai.Evidence,
	})
	// Severity can only escalate, never downgrade.
	if SeverityRank(ai.Severity) < SeverityRank(target.Severity) {
		target.Severity = ai.Severity
	}
}

func areFindingsDuplicate(a, b Finding) bool {
	if a.Category != b.Category {
		return false
	}
	if a.RuleID != "" && b.RuleID != "" && a.RuleID != b.RuleID {
		return false
	}
	au, ap, an := evidenceRefSets(a)
	bu, bp, bn := evidenceRefSets(b)
	sharedNets := setIntersectCount(an, bn)
	sharedUIDs := setIntersectCount(au, bu)
	sharedPins := setIntersectCount(ap, bp)
	if sharedNets == 0 && sharedPins == 0 {
		return false
	}
	unionA := map[string]bool{}
	for k := range au {
		unionA[k] = true
	}
	for k := range ap {
		unionA[k] = true
	}
	unionB := map[string]bool{}
	for k := range bu {
		unionB[k] = true
	}
	for k := range bp {
		unionB[k] = true
	}
	j := jaccard(unionA, unionB)
	return (j >= 0.5 && (sharedNets >= 1 || sharedPins >= 1)) || (sharedNets >= 1 && (sharedPins >= 1 || sharedUIDs >= 1))
}

func evidenceRefSets(f Finding) (uids, pins, nets map[string]bool) {
	uids, pins, nets = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, e := range f.Evidence {
		if e.UID != "" {
			uids[e.UID] = true
		}
		if e.Kind == "pin" && e.UID != "" && e.Pin != "" {
			pins[e.UID+":"+e.Pin] = true
		}
		if e.Kind == "net" && e.Net != "" {
			nets[e.Net] = true
		}
		if e.Kind == "drc" && e.Name != "" {
			nets[e.Name] = true
		}
	}
	return uids, pins, nets
}

func setIntersectCount(a, b map[string]bool) int {
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 0
	}
	inter := setIntersectCount(a, b)
	return float64(inter) / float64(len(a)+len(b)-inter)
}

func isProtectedFinding(f Finding) bool {
	return f.Severity == "P0" || f.Severity == "P1" || f.Source == "ai" || len(f.AIEnhancements) > 0
}

func noiseDropRank(f Finding) int {
	if f.RuleID == "R020" || f.RuleID == "R026" {
		return 0
	}
	if f.Severity == "P3" {
		return 1
	}
	return 2
}

func findingMatchesScope(f Finding, scope string, model *Model) bool {
	if strings.TrimSpace(scope) == "" {
		return true
	}
	uids, _, nets := evidenceRefSets(f)
	desSet := map[string]bool{}
	for _, d := range f.Location.Designators {
		desSet[d] = true
	}
	for _, cl := range strings.Split(scope, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(cl), ":")
		if !ok {
			continue
		}
		kl, vl := strings.ToLower(strings.TrimSpace(k)), strings.ToLower(strings.TrimSpace(v))
		switch kl {
		case "page":
			hit := false
			for _, p := range f.Location.Pages {
				if pageLabelMatches(p, "", vl) {
					hit = true
					break
				}
			}
			if !hit {
				for _, c := range model.Components {
					if uids[c.UID] && pageLabelMatches(c.Page, c.PageKey, vl) {
						hit = true
						break
					}
				}
			}
			if !hit {
				return false
			}
		case "net":
			if !nets[strings.TrimSpace(v)] {
				return false
			}
		case "designator", "ref":
			if !desSet[strings.TrimSpace(v)] {
				return false
			}
		case "uid":
			if !uids[strings.TrimSpace(v)] {
				return false
			}
		case "category":
			if !strings.EqualFold(f.Category, strings.TrimSpace(v)) {
				return false
			}
		}
	}
	return true
}

func sortFindings(list []Finding) {
	sort.SliceStable(list, func(i, j int) bool {
		si, sj := SeverityRank(list[i].Severity), SeverityRank(list[j].Severity)
		if si != sj {
			return si < sj
		}
		ci, cj := ConfidenceRank(list[i].Confidence), ConfidenceRank(list[j].Confidence)
		if ci != cj {
			return ci < cj
		}
		return list[i].ID < list[j].ID
	})
}
