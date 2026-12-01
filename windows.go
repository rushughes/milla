package main

import "fmt"

type lineSpan struct {
	From int
	To   int
}

func windowFits(size, reserve, model int) bool {
	return size > 0 && reserve >= 0 && model > 0 && size+reserve <= model
}

func windowsFromCosts(costs []int, size, overlap int) ([]lineSpan, error) {
	if size <= 0 {
		return nil, fmt.Errorf("window size must be positive")
	}
	if overlap < 0 || overlap >= size {
		return nil, fmt.Errorf("overlap must be in [0, size)")
	}

	n := len(costs)
	if n == 0 {
		return nil, nil
	}

	prefix := make([]int, n+1)
	for i, cost := range costs {
		if cost < 1 {
			cost = 1
		}
		prefix[i+1] = prefix[i] + cost
	}

	stride := size - overlap
	var spans []lineSpan
	startTok := 0
	for startTok < prefix[n] {
		endTok := startTok + size
		if endTok > prefix[n] {
			endTok = prefix[n]
		}
		from := tokenLine(prefix, startTok)
		to := tokenLine(prefix, endTok-1) + 1
		if to <= from {
			to = from + 1
		}
		if to > n {
			to = n
		}
		spans = append(spans, lineSpan{From: from, To: to})
		if to >= n {
			break
		}
		startTok += stride
	}

	return spans, nil
}

func tokenLine(prefix []int, tok int) int {
	lo, hi := 0, len(prefix)-1
	for lo < hi {
		mid := (lo + hi) / 2
		if prefix[mid+1] <= tok {
			lo = mid + 1
			continue
		}
		hi = mid
	}

	return lo
}

func overlapTokens(costs []int, left, right lineSpan) int {
	if right.From >= left.To || right.From < left.From {
		return 0
	}
	sum := 0
	for i := right.From; i < left.To && i < len(costs); i++ {
		cost := costs[i]
		if cost < 1 {
			cost = 1
		}
		sum += cost
	}

	return sum
}
