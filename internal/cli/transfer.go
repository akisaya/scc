package cli

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// transfer tracks a command's files, several of which may be in flight at
// once, and draws one progress line for all of them on an interactive stderr.
type transfer struct {
	mu                        sync.Mutex
	action                    string
	total, completed, skipped int
	totalBytes                int64 // sum of the sizes to transfer
	bytes                     int64 // bytes of the files that finished
	active                    []*item
	started, updated          time.Time
	interactive               bool
	shown                     bool // a progress line is on the screen
	width                     int  // terminal columns, 0 when unknown
}

// item is one file in flight.
type item struct {
	t             *transfer
	label         string
	size, current int64
	streaming     bool // bytes are counted as they go; a server-side copy has none
}

func newTransfer(action string, total int, totalBytes int64) *transfer {
	t := &transfer{action: action, total: total, totalBytes: totalBytes, started: time.Now(),
		interactive: isTerminal(os.Stdout) && isTerminal(os.Stderr)}
	if t.interactive {
		t.width = terminalWidth(os.Stderr)
	}
	return t
}

func terminalWidth(f *os.File) int {
	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil || width <= 0 {
		return 0
	}
	return width
}

// begin starts a file whose bytes are counted with add or Write.
func (t *transfer) begin(label string, size int64) *item { return t.start(label, size, true) }

// beginCopy starts a server-side copy, which reports no bytes on the way.
func (t *transfer) beginCopy(label string, size int64) *item { return t.start(label, size, false) }

func (t *transfer) start(label string, size int64, streaming bool) *item {
	t.mu.Lock()
	defer t.mu.Unlock()
	it := &item{t: t, label: label, size: size, streaming: streaming}
	t.active = append(t.active, it)
	if !t.shown {
		t.updated = time.Time{}
	}
	t.render()
	return it
}

// add counts n bytes sent or received; a negative n takes bytes back, as when
// a part is rewound to be sent again.
func (it *item) add(n int64) {
	it.t.mu.Lock()
	defer it.t.mu.Unlock()
	it.current += n
	it.t.render()
}

func (it *item) Write(p []byte) (int, error) {
	it.add(int64(len(p)))
	return len(p), nil
}

// end takes it off the progress line. It is safe to call more than once.
func (t *transfer) end(it *item) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.remove(it)
}

func (t *transfer) remove(it *item) {
	for i, a := range t.active {
		if a == it {
			t.active = append(t.active[:i], t.active[i+1:]...)
			return
		}
	}
}

func (t *transfer) render() {
	if !t.interactive || len(t.active) == 0 || time.Since(t.updated) < 150*time.Millisecond {
		return
	}
	t.updated = time.Now()
	t.shown = true
	fmt.Fprint(os.Stderr, t.fitLine())
}

const progressPrefix = "\r\033[2K"

// fitLine builds the progress line, shortened to the terminal width. The
// caller holds t.mu. One file in flight shows its own bytes; several show the
// command's totals and the name of the oldest.
func (t *transfer) fitLine() string {
	first := t.active[0]
	label := strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return '?'
		}
		return r
	}, first.label)
	number := t.completed + t.skipped + len(t.active)
	sent := t.bytes
	for _, a := range t.active {
		sent += a.current
	}
	speed := humanSize(int64(float64(sent)/max(time.Since(t.started).Seconds(), 0.001))) + "/s"
	format := func(l string) string {
		if len(t.active) > 1 {
			done := humanSize(sent)
			if t.totalBytes > 0 {
				done += fmt.Sprintf("/%s (%3.0f%%)", humanSize(t.totalBytes), min(100, 100*float64(sent)/float64(t.totalBytes)))
			}
			return fmt.Sprintf(progressPrefix+"%d/%d %s %s %s (+%d)", number, t.total, done, speed, l, len(t.active)-1)
		}
		if !first.streaming {
			return fmt.Sprintf(progressPrefix+"%d/%d copying %s (%s)", number, t.total, l, humanSize(first.size))
		}
		percent := float64(0)
		if first.size > 0 {
			percent = min(100, 100*float64(first.current)/float64(first.size))
		}
		return fmt.Sprintf(progressPrefix+"%d/%d %s: %s/%s (%3.0f%%) %s", number, t.total, l, humanSize(first.current), humanSize(first.size), percent, speed)
	}
	line := format(label)
	// A line wider than the terminal wraps, and the "\r" that clears it cannot
	// reach the wrapped remainder. Shorten the label instead, keeping its end
	// where the file name is. One column is left free because a line that fills
	// the last cell may already wrap on some terminals.
	if t.width > 0 {
		// The carriage return and clear-line escape take no terminal cells.
		visible := strings.TrimPrefix(line, progressPrefix)
		if over := displayWidth(visible) - (t.width - 1); over > 0 {
			label = trimToWidth(label, displayWidth(label)-over)
			line = format(label)
		}
	}
	return line
}

// displayWidth counts terminal cells, treating East Asian wide characters as
// the two columns they occupy.
func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		n += cellWidth(r)
	}
	return n
}

func cellWidth(r rune) int {
	switch {
	case r >= 0x1100 && r <= 0x115F, // Hangul Jamo
		r >= 0x2E80 && r <= 0xA4CF && r != 0x303F, // CJK radicals to Yi
		r >= 0xAC00 && r <= 0xD7A3,                // Hangul syllables
		r >= 0xF900 && r <= 0xFAFF,                // CJK compatibility ideographs
		r >= 0xFE30 && r <= 0xFE4F,                // CJK compatibility forms
		r >= 0xFF00 && r <= 0xFF60,                // fullwidth forms
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x20000 && r <= 0x3FFFD:
		return 2
	}
	return 1
}

// trimToWidth shortens s to at most max cells by dropping its start, so the
// end, usually the file name, stays visible. It is a no-op when max is not a
// positive number or when s already fits.
func trimToWidth(s string, max int) string {
	if max <= 0 || displayWidth(s) <= max {
		return s
	}
	runes := []rune(s)
	i, width := len(runes), cellWidth('…')
	for i > 0 && width+cellWidth(runes[i-1]) <= max {
		width += cellWidth(runes[i-1])
		i--
	}
	if i == len(runes) {
		return "…"
	}
	return "…" + string(runes[i:])
}

// clear erases the progress line so other output starts on a clean line. The
// caller holds t.mu; the next update draws the line again.
func (t *transfer) clear() {
	if t.shown {
		fmt.Fprint(os.Stderr, progressPrefix)
		t.shown = false
		t.updated = time.Time{}
	}
}

// success records a finished file; it may be nil for a file that never began.
func (t *transfer) success(it *item, src, dst string, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.remove(it)
	t.clear()
	t.completed++
	t.bytes += size
	fmt.Printf("%s -> %s\n", src, dst)
}

func (t *transfer) skip(it *item, dst string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.remove(it)
	t.clear()
	t.skipped++
	fmt.Fprintf(os.Stderr, "skipped %s (already exists)\n", dst)
}

// warn prints a line to stderr without leaving the progress line under it.
func (t *transfer) warn(format string, a ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
	fmt.Fprintf(os.Stderr, format, a...)
}

// finish prints the summary. A command that failed before anything was
// transferred or skipped leaves it out: its error says everything, and a line
// of zeros above it is only noise.
func (t *transfer) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active = nil
	t.clear()
	if err != nil && t.completed == 0 && t.skipped == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "%s %d file(s), %s; skipped %d\n", t.action, t.completed, humanSize(t.bytes), t.skipped)
}
