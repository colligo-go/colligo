package logf

import (
	"context"
	"fmt"
	"io"
	"log/slog"
)

// Logger writes typed fields as text lines through log/slog. Every value
// reaches the output through its own String or Error method, so a secret/
// type prints redacted here exactly as it does with fmt.
type Logger struct {
	out *slog.Logger
}

// NewLogger returns a Logger that writes to w what is at least as severe as
// least. A nil *Logger is valid and writes nothing.
func NewLogger(w io.Writer, least slog.Level) *Logger {
	return &Logger{out: slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: least}))}
}

func (l *Logger) Debug(msg string, fields ...Field) { l.write(slog.LevelDebug, msg, fields) }
func (l *Logger) Info(msg string, fields ...Field)  { l.write(slog.LevelInfo, msg, fields) }
func (l *Logger) Warn(msg string, fields ...Field)  { l.write(slog.LevelWarn, msg, fields) }
func (l *Logger) Error(msg string, fields ...Field) { l.write(slog.LevelError, msg, fields) }

func (l *Logger) write(level slog.Level, msg string, fields []Field) {
	if l == nil {
		return
	}
	attrs := make([]slog.Attr, len(fields))
	for i, f := range fields {
		attrs[i] = slog.String(f.label, fmt.Sprint(f.value))
	}
	l.out.LogAttrs(context.Background(), level, msg, attrs...)
}
