package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

type transfer struct {
	mu                        sync.Mutex
	action                    string
	total, completed, skipped int
	bytes, current, size      int64
	label                     string
	started, updated          time.Time
	interactive               bool
	streaming                 bool
	width                     int // terminal columns, 0 when unknown
}

func newTransfer(action string, total int) *transfer {
	t := &transfer{action: action, total: total, interactive: isTerminal(os.Stdout) && isTerminal(os.Stderr)}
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

func (t *transfer) begin(label string, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.label, t.size, t.current = label, size, 0
	t.streaming = true
	t.started, t.updated = time.Now(), time.Time{}
	t.render()
}

func (t *transfer) beginCopy(label string, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.label, t.size, t.current, t.streaming = label, size, 0, false
	t.started, t.updated = time.Now(), time.Time{}
	t.render()
}

func (t *transfer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.current += int64(len(p))
	t.render()
	return len(p), nil
}

func (t *transfer) render() {
	if !t.interactive || t.label == "" || time.Since(t.updated) < 150*time.Millisecond {
		return
	}
	t.updated = time.Now()
	fmt.Fprint(os.Stderr, t.fitLine())
}

const progressPrefix = "\r\033[2K"

// fitLine builds the progress line, shortened to the terminal width. The
// caller holds t.mu.
func (t *transfer) fitLine() string {
	label := strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return '?'
		}
		return r
	}, t.label)
	format := func(l string) string {
		if !t.streaming {
			return fmt.Sprintf(progressPrefix+"%d/%d copying %s (%s)", t.completed+t.skipped+1, t.total, l, humanSize(t.size))
		}
		percent := float64(0)
		if t.size > 0 {
			percent = min(100, 100*float64(t.current)/float64(t.size))
		}
		speed := int64(float64(t.current) / max(time.Since(t.started).Seconds(), 0.001))
		return fmt.Sprintf(progressPrefix+"%d/%d %s: %s/%s (%3.0f%%) %s/s", t.completed+t.skipped+1, t.total, l, humanSize(t.current), humanSize(t.size), percent, humanSize(speed))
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

func (t *transfer) clear() {
	if t.interactive && t.label != "" {
		fmt.Fprint(os.Stderr, "\r\033[2K")
	}
	t.label = ""
}

func (t *transfer) success(src, dst string, size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
	t.completed++
	t.bytes += size
	fmt.Printf("%s -> %s\n", src, dst)
}

func (t *transfer) skip(dst string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
	t.skipped++
	fmt.Fprintf(os.Stderr, "skipped %s (already exists)\n", dst)
}

// finish prints the summary. A command that failed before anything was
// transferred or skipped leaves it out: its error says everything, and a line
// of zeros above it is only noise.
func (t *transfer) finish(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.clear()
	if err != nil && t.completed == 0 && t.skipped == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "%s %d file(s), %s; skipped %d\n", t.action, t.completed, humanSize(t.bytes), t.skipped)
}

type progressSeeker struct {
	io.ReadSeeker
	progress *transfer
}

func (r *progressSeeker) Read(p []byte) (int, error) {
	n, err := r.ReadSeeker.Read(p)
	r.progress.Write(p[:n])
	return n, err
}

func (r *progressSeeker) Seek(offset int64, whence int) (int64, error) {
	position, err := r.ReadSeeker.Seek(offset, whence)
	if err == nil {
		r.progress.mu.Lock()
		r.progress.current = position
		if position == 0 {
			// Over plain http the SDK reads the file once to sign it, then
			// rewinds and sends it; the speed counts from the rewind.
			r.progress.started = time.Now()
		}
		r.progress.mu.Unlock()
	}
	return position, err
}
