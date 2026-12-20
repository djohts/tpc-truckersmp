package tui

import (
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
)

type logMsg []string

// logBuffer hands log output over to the interface. Writing never blocks, so logging is safe
// from anywhere, including the interface's own Update.
type logBuffer struct {
	mu    sync.Mutex
	lines []string
	ready chan struct{}
}

func newLogBuffer() *logBuffer {
	return &logBuffer{ready: make(chan struct{}, 1)}
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.lines = append(b.lines, strings.Split(strings.TrimRight(string(p), "\n"), "\n")...)
	b.mu.Unlock()

	select {
	case b.ready <- struct{}{}:
	default:
	}
	return len(p), nil
}

// wait is a command that returns the next batch of lines.
func (b *logBuffer) wait() tea.Msg {
	<-b.ready
	b.mu.Lock()
	defer b.mu.Unlock()
	lines := b.lines
	b.lines = nil
	return logMsg(lines)
}
