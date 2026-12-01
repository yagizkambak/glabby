package listview

import (
	"time"

	"gitlab.com/yagizkambak/glabby/internal/model"
)

// Pager is the state of a one-shot, paged list: the rows loaded so far, the
// cursor of the next page and whether a request is in flight. The view owns
// the fetching; it asks the Pager for a sequence number before each request
// and hands the result back with it, so an answer to a request that was
// overtaken (a new filter, a reload) is dropped instead of shown.
type Pager[T any] struct {
	Items    []T
	Total    int // the server's count, never below len(Items)
	Loaded   bool
	Loading  bool
	Err      error
	LoadedAt time.Time

	seq    int
	next   string
	paging bool // the request in flight asks for a further page, not the first
}

// Reset starts a first-page request and returns its sequence number. The rows
// stay until the answer arrives (a reload); Clear drops them first when they
// no longer match what is asked for.
func (p *Pager[T]) Reset() (seq int) {
	p.seq++
	p.Loading, p.paging, p.next, p.Err = true, false, "", nil
	return p.seq
}

// Clear drops the rows, so rows of a previous filter are never shown as if
// they matched the new one.
func (p *Pager[T]) Clear() {
	p.Items, p.Total, p.Loaded, p.Err = nil, 0, false, nil
}

// Want reports whether the page after the current one should be requested:
// the selection is on the last row, a next page exists, nothing is in flight
// and the last request did not fail (Reset retries).
func (p *Pager[T]) Want(sel int) bool {
	return p.Loaded && !p.Loading && p.Err == nil && p.next != "" && sel >= len(p.Items)-1
}

// Next marks the next page as requested and returns the sequence number and
// cursor to ask for. Call it only after Want returned true.
func (p *Pager[T]) Next() (seq int, after string) {
	p.Loading, p.paging = true, true
	return p.seq, p.next
}

// Apply stores the answer to the request numbered seq. It returns false, and
// changes nothing, when that request was overtaken. An error keeps the rows
// (they are stale, not wrong) and stops paging until the next Reset.
func (p *Pager[T]) Apply(seq int, page model.Page[T], err error, now time.Time) bool {
	if seq != p.seq {
		return false
	}
	p.Loading = false
	if err != nil {
		p.Err, p.paging = err, false
		return true
	}
	if p.paging {
		p.Items = append(p.Items, page.Items...)
	} else {
		p.Items = page.Items
	}
	p.paging, p.next, p.Err = false, page.Next, nil
	p.Total = max(page.Total, len(p.Items))
	p.Loaded, p.LoadedAt = true, now
	return true
}

// Restore returns to the state prev, taken before a Reset, once the request
// it started failed: answers still on their way for any earlier request stay
// dropped. Nothing is in flight afterwards; a prev that was not loaded, or was
// loading, needs a new request from the caller (Reset).
func (p *Pager[T]) Restore(prev Pager[T]) {
	seq := p.seq + 1
	*p = prev
	p.seq, p.Loading, p.paging = seq, false, false
}
