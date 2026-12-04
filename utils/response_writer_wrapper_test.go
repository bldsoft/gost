package utils

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWrapResponseWriterDoubleRedirect(t *testing.T) {
	r := httptest.NewRequest("GET", "http://0", nil)

	cases := []struct {
		name             string
		writerWrap       func(w http.ResponseWriter) http.ResponseWriter
		expectedLocation string
		expectedStatus   int
	}{
		{
			name:             "raw response writer",
			writerWrap:       func(w http.ResponseWriter) http.ResponseWriter { return w },
			expectedLocation: "/first",
			expectedStatus:   http.StatusMovedPermanently,
		},
		{
			name:             "wrapped response writer",
			writerWrap:       func(w http.ResponseWriter) http.ResponseWriter { return WrapResponseWriter(w) },
			expectedLocation: "/second",
			expectedStatus:   http.StatusTemporaryRedirect,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			ww := tc.writerWrap(w)
			http.Redirect(ww, r, "/first", http.StatusMovedPermanently)
			http.Redirect(ww, r, "/second", http.StatusTemporaryRedirect)
			if wrapped, ok := UnwrapResponseWriter(ww); ok {
				_, err := wrapped.Flush()
				require.NoError(t, err)
			}

			response := w.Result()
			require.Equal(t, tc.expectedLocation, response.Header.Get("Location"))
			require.Equal(t, tc.expectedStatus, response.StatusCode)
		})
	}
}

func BenchmarkWrapResponseWriterServer(b *testing.B) {
	cases := []struct {
		name       string
		middleware func(next http.Handler) http.Handler
	}{
		{"raw response writer", func(next http.Handler) http.Handler {
			return next
		}},
		{"wrapped response writer", func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ww := WrapResponseWriter(w)
				defer func() { _, _ = ww.Flush() }()
				next.ServeHTTP(ww, r)
			})
		}},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			const KB = 1024
			const MB = 1024 * KB
			body := make([]byte, 5*MB)
			var handler http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write(body)
			})
			handler = c.middleware(handler)
			srv := httptest.NewServer(handler)
			defer srv.Close()

			r, _ := http.NewRequest("GET", srv.URL, nil)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				resp, _ := http.DefaultClient.Do(r)
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		})
	}
}
