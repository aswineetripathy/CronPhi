package calc

import (
	"errors"
	"fmt"
	"sort"

	"github.com/google/uuid"
)

// Allocate divides total into len(weights) integer parts proportional to weights, summing exactly
// to total (largest-remainder method; ties go to the earlier part). All-zero weights split evenly.
func Allocate(total int64, weights []int64) []int64 {
	n := len(weights)
	out := make([]int64, n)
	if n == 0 {
		return out
	}
	neg := total < 0
	if neg {
		total = -total
	}
	var sum int64
	for _, w := range weights {
		if w < 0 {
			w = 0
		}
		sum += w
	}
	if sum == 0 {
		weights = make([]int64, n)
		for i := range weights {
			weights[i] = 1
		}
		sum = int64(n)
	}
	type rem struct {
		i int
		r int64
	}
	rems := make([]rem, n)
	var given int64
	for i, w := range weights {
		if w < 0 {
			w = 0
		}
		out[i] = total * w / sum
		rems[i] = rem{i, total * w % sum}
		given += out[i]
	}
	sort.SliceStable(rems, func(a, b int) bool { return rems[a].r > rems[b].r })
	for j := 0; given < total; j++ {
		out[rems[j%n].i]++
		given++
	}
	if neg {
		for i := range out {
			out[i] = -out[i]
		}
	}
	return out
}

// SplitEqual divides an amount into n shares that differ by at most one paisa (W-44 "equally").
func SplitEqual(amount int64, n int) ([]int64, error) {
	if n < 2 || n > 50 {
		return nil, errors.New("split between 2 and 50 ways")
	}
	return Allocate(amount, make([]int64, n)), nil
}

// SplitByItems divides a bill's grand total between groups of its lines (W-44 "by item"). Every
// line that isn't voided must be in exactly one group. Each group pays its own lines, its share of
// each tax class's discount and tax (in proportion to its lines in that class), and a share of the
// round-off, so the shares add up exactly to the grand total.
func SplitByItems(b Bill, groups [][]uuid.UUID) ([]int64, error) {
	if len(groups) < 2 || len(groups) > 50 {
		return nil, errors.New("split between 2 and 50 groups")
	}
	owner := map[uuid.UUID]int{}
	for gi, g := range groups {
		if len(g) == 0 {
			return nil, fmt.Errorf("group %d is empty", gi+1)
		}
		for _, id := range g {
			if _, dup := owner[id]; dup {
				return nil, fmt.Errorf("an item is in more than one group")
			}
			owner[id] = gi
		}
	}
	type key struct {
		id   uuid.UUID
		rate int32
	}
	// Line totals per group per tax class.
	perClass := map[key][]int64{}
	for _, l := range b.Lines {
		gi, ok := owner[l.OrderItemID]
		if l.Voided {
			if ok {
				return nil, errors.New("a voided item can't be in a share")
			}
			continue
		}
		if !ok {
			return nil, fmt.Errorf("%s isn't in any group", l.Name)
		}
		delete(owner, l.OrderItemID)
		k := key{l.TaxClassID, l.TaxRateBP}
		if perClass[k] == nil {
			perClass[k] = make([]int64, len(groups))
		}
		perClass[k][gi] += l.Total
	}
	if len(owner) > 0 {
		return nil, errors.New("an item isn't on this bill")
	}
	pre := make([]int64, len(groups)) // per group before round-off
	for _, t := range b.Taxes {
		w := perClass[key{t.TaxClassID, t.RateBP}]
		if w == nil {
			continue
		}
		var classTotal int64
		for _, x := range w {
			classTotal += x
		}
		disc := Allocate(classTotal-t.Taxable, w)
		tax := Allocate(t.Amount, w)
		for gi := range groups {
			pre[gi] += w[gi] - disc[gi] + tax[gi]
		}
	}
	round := Allocate(b.RoundOff, pre)
	out := make([]int64, len(groups))
	var sum int64
	for gi := range groups {
		out[gi] = pre[gi] + round[gi]
		sum += out[gi]
	}
	if sum != b.GrandTotal {
		return nil, fmt.Errorf("internal: shares %d ≠ total %d", sum, b.GrandTotal)
	}
	return out, nil
}
