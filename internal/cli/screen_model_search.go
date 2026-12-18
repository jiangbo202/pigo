package cli

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
)

// Lower scores rank first. Keep catalog order when matches are equally good.
func rankModelChoices(items []string, names map[string]string, query string) []string {
	fields := strings.FieldsFunc(query, func(r rune) bool { return unicode.IsSpace(r) || r == '/' })
	if len(fields) == 0 {
		return items
	}
	type term struct{ text, swapped []rune }
	terms := make([]term, 0, len(fields))
	for _, field := range fields {
		text := []rune(field)
		terms = append(terms, term{text: text, swapped: swapModelVersion(text)})
	}

	type match struct {
		label string
		score int
		exact bool
	}
	var matches []match
nextModel:
	for _, item := range items {
		text := []rune(strings.ToLower(item))
		total := 0
		for _, term := range terms {
			score, ok := scoreModelTerm(term.text, text)
			if term.swapped != nil {
				swapped, found := scoreModelTerm(term.swapped, text)
				// Prefer the typed order when the two alignments are close.
				const swapPenalty = 50
				if found && (!ok || swapped+swapPenalty < score) {
					score, ok = swapped+swapPenalty, true
				}
			}
			if !ok {
				continue nextModel
			}
			total += score
		}
		matches = append(matches, match{label: item, score: total, exact: strings.EqualFold(names[item], query)})
	}
	slices.SortStableFunc(matches, func(a, b match) int {
		switch {
		case a.exact && !b.exact:
			return -1
		case b.exact && !a.exact:
			return 1
		default:
			return cmp.Compare(a.score, b.score)
		}
	})
	results := make([]string, 0, len(matches))
	for _, match := range matches {
		results = append(results, match.label)
	}
	return results
}

func swapModelVersion(text []rune) []rune {
	split := modelSearchRun(text)
	if split == 0 || split == len(text) || split+modelSearchRun(text[split:]) != len(text) {
		return nil
	}
	return append(slices.Clone(text[split:]), text[:split]...)
}

func modelSearchRun(text []rune) int {
	var sameKind func(rune) bool
	switch {
	case unicode.IsLetter(text[0]):
		sameKind = unicode.IsLetter
	case unicode.IsDigit(text[0]):
		sameKind = unicode.IsDigit
	default:
		return 0
	}
	for i, r := range text {
		if !sameKind(r) {
			return i
		}
	}
	return len(text)
}

func scoreModelTerm(query, text []rune) (int, bool) {
	best, ok := scoreModelAlignment(query, text, 0)
	if !ok {
		return 0, false
	}
	// A greedy match can take letters from the provider or another word.
	// Retry at each contiguous model word (or leading version) in the label.
	anchor := query
	if run := modelSearchRun(query); run >= 2 {
		anchor = query[:run]
	}
	for i := slices.Index(text, query[0]) + 1; i+len(anchor) <= len(text); i++ {
		if !slices.Equal(text[i:i+len(anchor)], anchor) {
			continue
		}
		score, found := scoreModelAlignment(query, text, i)
		if !found {
			break
		}
		best = min(best, score)
	}
	return best, true
}

func scoreModelAlignment(query, text []rune, start int) (int, bool) {
	score, previous, consecutive := 0, -1, 0
	for _, char := range query {
		offset := slices.Index(text[start:], char)
		if offset < 0 {
			return 0, false
		}
		position := start + offset
		switch {
		case position == previous+1:
			consecutive++
			score -= consecutive * 50
		case previous >= 0:
			consecutive = 0
			score += (position - previous - 1) * 20
		}
		if position == 0 || unicode.IsSpace(text[position-1]) || strings.ContainsRune("-_./:·", text[position-1]) {
			score -= 100
		}
		score += position
		previous, start = position, position+1
	}
	return score, true
}
