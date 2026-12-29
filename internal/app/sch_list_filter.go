package app

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// processSchListOutput annotates drawing sheet/frame placeholder records with
// isSheetFrame:true, attaches partCount/sheetCount/nonPartCount summaries, and
// applies optional --parts-only or --exclude-sheet filtering while preserving
// all other envelope/result fields.
func processSchListOutput(raw []byte, partsOnly, excludeSheet bool) ([]byte, error) {
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode sch list response: %w", err)
	}
	result, ok := env["result"].(map[string]any)
	if !ok {
		return raw, nil
	}
	items, ok := result["components"].([]any)
	if !ok {
		return raw, nil
	}

	out := make([]any, 0, len(items))
	partCount := 0
	sheetCount := 0
	nonPartCount := 0
	excludedSheetCount := 0
	for _, item := range items {
		rec, isMap := item.(map[string]any)
		if !isMap {
			if !partsOnly {
				out = append(out, item)
				nonPartCount++
			}
			continue
		}
		ctype, _ := rec["componentType"].(string)
		isSheet := ctype == "sheet"
		if isSheet {
			rec["isSheetFrame"] = true
		}
		if partsOnly && ctype != "part" {
			if isSheet {
				excludedSheetCount++
			}
			continue
		}
		if excludeSheet && isSheet {
			excludedSheetCount++
			continue
		}
		if ctype == "part" {
			partCount++
		} else {
			nonPartCount++
			if isSheet {
				sheetCount++
			}
		}
		out = append(out, rec)
	}

	result["components"] = out
	result["count"] = len(out)
	result["partCount"] = partCount
	result["sheetCount"] = sheetCount
	result["nonPartCount"] = nonPartCount
	if excludeSheet || (partsOnly && excludedSheetCount > 0) {
		result["excludedSheetCount"] = excludedSheetCount
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(env); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
