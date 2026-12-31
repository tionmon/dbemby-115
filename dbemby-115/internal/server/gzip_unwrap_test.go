package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	readDeadlineSet bool
}

func (d *deadlineRecorder) SetReadDeadline(_ time.Time) error {
	d.readDeadlineSet = true
	return nil
}

func TestBufferedGzipResponseWriterUnwrapSupportsResponseController(t *testing.T) {
	base := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	gzw := &bufferedGzipResponseWriter{ResponseWriter: base}

	rc := http.NewResponseController(gzw)
	if err := rc.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline via ResponseController on bufferedGzipResponseWriter failed: %v", err)
	}
	if !base.readDeadlineSet {
		t.Fatal("expected underlying ResponseWriter.SetReadDeadline to be called via Unwrap()")
	}
}
