package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// msgNotStarted answers an item the time budget left out.
const msgNotStarted = "not started before the time budget ended; send it again"

// BatchItem is the outcome of one item of a batch write.
type BatchItem struct {
	Index  int    `json:"index" jsonschema:"position of the item in the request, from 0"`
	Status string `json:"status" jsonschema:"ok, error or not_started"`
	ID     string `json:"id" jsonschema:"the property or sitemap of the item"`
	Error  string `json:"error,omitempty" jsonschema:"why the item failed"`
}

// BatchOutput answers the batch writes: one result per input item.
type BatchOutput struct {
	Summary string      `json:"summary" jsonschema:"one line, for example 2 submitted, 1 failed: item 1"`
	Results []BatchItem `json:"results"`
}

func (o BatchOutput) resultCount() int { return len(o.Results) }

func (o BatchOutput) itemStatuses() []string {
	return statuses(o.Results, func(r BatchItem) string { return r.Status })
}

func statuses[R any](results []R, status func(R) string) []string {
	out := make([]string, 0, len(results))
	for _, r := range results {
		out = append(out, status(r))
	}

	return out
}

// batchWrite is one batch write: each id is checked, then applied, on its own.
type batchWrite struct {
	tool, verb string
	ids        []string
	// check refuses an id without calling Google.
	check func(id string) error
	// apply changes one item at Google.
	apply func(ctx context.Context, id string) error
	// notFound words a 404 on one item.
	notFound string
}

// runWrites applies a batch. Items are independent: one failure does not stop
// the others, and nothing is rolled back.
func (t toolset) runWrites(ctx context.Context, b batchWrite) (BatchOutput, error) {
	if err := t.charge(ctx, true, len(b.ids)); err != nil {
		return BatchOutput{}, err
	}

	var (
		results  = make([]BatchItem, len(b.ids))
		il       = t.itemLog(b.tool)
		stop     firstErr
		firstUse = firstUses(b.ids)
	)

	notStarted := forEach(ctx, len(b.ids), func(ctx context.Context, i int) {
		r := BatchItem{Index: i, Status: itemOK, ID: value(b.ids[i])}

		switch err := b.check(b.ids[i]); {
		case err != nil:
			r.Status, r.Error = itemError, il.invalid(ctx, i, err)
		case firstUse[b.ids[i]] != i:
			r.Status = itemError
			r.Error = il.invalid(ctx, i, newInputError(fmt.Sprintf("same as item %d", firstUse[b.ids[i]])))
		case stop.get() != nil:
			// The account itself is refused (revoked access, quota): the
			// remaining items would only fail the same way.
			r.Status, r.Error = itemNotStarted, stop.get().Error()
		default:
			if err := b.apply(ctx, b.ids[i]); err != nil {
				text, fatal := il.classify(ctx, i, err, b.notFound)
				if fatal != nil {
					stop.set(fatal)
					il.failed(ctx, i, fatal)

					text = fatal.Error()
				}

				r.Status, r.Error = itemError, text
			}
		}

		results[i] = r
	})

	for _, i := range notStarted {
		results[i] = BatchItem{Index: i, Status: itemNotStarted, ID: value(b.ids[i]), Error: msgNotStarted}
	}

	// A failure of the whole account fails the call, unless an item was
	// already changed: the answer must then say which.
	if err := stop.get(); err != nil && !anyOK(results) {
		return BatchOutput{}, err
	}

	return BatchOutput{
		Summary: summarize(b.verb, results, func(r BatchItem) (string, int) { return r.Status, r.Index }), Results: results,
	}, nil
}

func anyOK(results []BatchItem) bool {
	for _, r := range results {
		if r.Status == itemOK {
			return true
		}
	}

	return false
}

// firstUses maps each id to the first index holding it, so a repeated id is
// refused instead of being applied twice at once.
func firstUses(ids []string) map[string]int {
	out := make(map[string]int, len(ids))

	for i, id := range ids {
		if _, seen := out[id]; !seen {
			out[id] = i
		}
	}

	return out
}

// summarize builds the one-line summary of a batch: "2 read, 1 failed: item 1".
func summarize[R any](verb string, results []R, key func(R) (status string, index int)) string {
	var (
		ok     int
		failed []string
		notRun []string
	)

	for _, r := range results {
		status, index := key(r)

		switch status {
		case itemOK:
			ok++
		case itemNotStarted:
			notRun = append(notRun, strconv.Itoa(index))
		default:
			failed = append(failed, strconv.Itoa(index))
		}
	}

	parts := []string{fmt.Sprintf("%d %s", ok, verb)}
	if len(failed) > 0 {
		parts = append(parts, fmt.Sprintf("%d failed: item %s", len(failed), strings.Join(failed, ", ")))
	}

	if len(notRun) > 0 {
		parts = append(parts, fmt.Sprintf("%d not started: item %s", len(notRun), strings.Join(notRun, ", ")))
	}

	return strings.Join(parts, ", ")
}
