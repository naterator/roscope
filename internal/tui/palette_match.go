//go:build !plan9

package tui

import (
	"slices"
	"strings"
	"unicode"
)

type paletteMatchItem struct {
	Key        string
	Text       string
	SearchText string
	Group      int
	Recent     int // lower values are more recently used
	Order      int
}

type fuzzyMatchResult struct {
	Score     int
	Positions []int // rune indexes in candidate
	Tier      int   // 0 exact, 1 prefix, 2 fuzzy
}

type paletteMatchResult struct {
	Item      paletteMatchItem
	Score     int
	Positions []int
	Tier      int
}

type fuzzyPath struct {
	score     int
	positions []int
	valid     bool
}

func foldedRunes(value string) []rune {
	runes := []rune(value)
	for i, r := range runes {
		runes[i] = unicode.ToLower(r)
	}
	return runes
}

func paletteWordStart(candidate []rune, index int) bool {
	return index == 0 || candidate[index-1] == ' ' || candidate[index-1] == '/' ||
		candidate[index-1] == '-' || candidate[index-1] == '_' || candidate[index-1] == ':'
}

func betterFuzzyPath(candidate, current fuzzyPath) bool {
	if !candidate.valid {
		return false
	}
	if !current.valid || candidate.score > current.score {
		return true
	}
	if candidate.score < current.score {
		return false
	}
	return slices.Compare(candidate.positions, current.positions) < 0
}

// fuzzyMatch scores an ordered, case-insensitive subsequence with word-boundary and
// consecutive-letter bonuses. Returned positions are rune indexes in candidate.
func fuzzyMatch(query, candidate string) (fuzzyMatchResult, bool) {
	queryRunes := foldedRunes(strings.TrimSpace(query))
	candidateRunes := foldedRunes(candidate)
	if len(queryRunes) == 0 {
		return fuzzyMatchResult{Score: 0, Tier: 2}, true
	}
	if len(candidateRunes) == 0 || len(queryRunes) > len(candidateRunes) {
		return fuzzyMatchResult{}, false
	}

	paths := make([][]fuzzyPath, len(queryRunes))
	for i := range paths {
		paths[i] = make([]fuzzyPath, len(candidateRunes))
	}
	for j, candidateRune := range candidateRunes {
		if candidateRune != queryRunes[0] {
			continue
		}
		score := 100 - j*3
		if j == 0 {
			score += 300
		}
		if paletteWordStart(candidateRunes, j) {
			score += 125
		}
		paths[0][j] = fuzzyPath{score: score, positions: []int{j}, valid: true}
	}

	for i := 1; i < len(queryRunes); i++ {
		for j, candidateRune := range candidateRunes {
			if candidateRune != queryRunes[i] {
				continue
			}
			var best fuzzyPath
			for previous := 0; previous < j; previous++ {
				prior := paths[i-1][previous]
				if !prior.valid {
					continue
				}
				gap := j - previous - 1
				score := prior.score + 100 - min(gap*9, 90)
				if gap == 0 {
					score += 85
				}
				if paletteWordStart(candidateRunes, j) {
					score += 125
				}
				path := fuzzyPath{score: score, positions: append(slices.Clone(prior.positions), j), valid: true}
				if betterFuzzyPath(path, best) {
					best = path
				}
			}
			paths[i][j] = best
		}
	}

	var best fuzzyPath
	for _, path := range paths[len(paths)-1] {
		if betterFuzzyPath(path, best) {
			best = path
		}
	}
	if !best.valid {
		return fuzzyMatchResult{}, false
	}

	tier := 2
	foldedQuery := string(queryRunes)
	foldedCandidate := string(candidateRunes)
	if foldedQuery == foldedCandidate {
		tier = 0
	} else if strings.HasPrefix(foldedCandidate, foldedQuery) {
		tier = 1
	}
	return fuzzyMatchResult{Score: best.score, Positions: best.positions, Tier: tier}, true
}

// rankPaletteMatches sorts exact before prefix before fuzzy, then by DP score,
// session recency, group priority, source order, and stable key/text.
func rankPaletteMatches(query string, items []paletteMatchItem) []paletteMatchResult {
	q := strings.TrimSpace(query)
	results := make([]paletteMatchResult, 0, len(items))
	for _, item := range items {
		if q == "" {
			results = append(results, paletteMatchResult{Item: item, Score: 0, Tier: 2})
			continue
		}
		// Match against display label first for best highlight positions; fall back to full SearchText.
		res, ok := fuzzyMatch(q, item.Text)
		if !ok && item.SearchText != "" {
			alt, okAlt := fuzzyMatch(q, item.SearchText)
			if !okAlt {
				continue
			}
			res = fuzzyMatchResult{Score: alt.Score - 20, Tier: max(1, alt.Tier)}
			ok = true
		}
		if !ok {
			continue
		}
		results = append(results, paletteMatchResult{
			Item:      item,
			Score:     res.Score,
			Positions: res.Positions,
			Tier:      res.Tier,
		})
	}
	slices.SortStableFunc(results, func(a, b paletteMatchResult) int {
		if q == "" {
			if a.Item.Group != b.Item.Group {
				return a.Item.Group - b.Item.Group
			}
			if a.Item.Order != b.Item.Order {
				return a.Item.Order - b.Item.Order
			}
			return strings.Compare(a.Item.Key, b.Item.Key)
		}
		if a.Tier != b.Tier {
			return a.Tier - b.Tier
		}
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		if a.Item.Recent != b.Item.Recent {
			return a.Item.Recent - b.Item.Recent
		}
		if a.Item.Group != b.Item.Group {
			return a.Item.Group - b.Item.Group
		}
		if a.Item.Order != b.Item.Order {
			return a.Item.Order - b.Item.Order
		}
		if a.Item.Key != b.Item.Key {
			return strings.Compare(a.Item.Key, b.Item.Key)
		}
		return strings.Compare(a.Item.Text, b.Item.Text)
	})
	return results
}
