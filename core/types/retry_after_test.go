package types

import (
	"net/http"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	t.Run("model.retry-after-valid-delay", func(t *testing.T) {
		now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

		tests := []struct {
			name   string
			header http.Header
			want   time.Duration
			wantOK bool
		}{
			{name: "seven seconds", header: http.Header{"Retry-After": {"7"}}, want: 7 * time.Second, wantOK: true},
			{name: "padded seconds", header: http.Header{"Retry-After": {" 7 "}}, want: 7 * time.Second, wantOK: true},
			{name: "future http date", header: http.Header{"Retry-After": {now.Add(90 * time.Second).UTC().Format(http.TimeFormat)}}, want: 90 * time.Second, wantOK: true},
			{name: "absent", header: nil, want: 0, wantOK: false},
			{name: "empty", header: http.Header{"Retry-After": {"  "}}, want: 0, wantOK: false},
			{name: "malformed", header: http.Header{"Retry-After": {"soon"}}, want: 0, wantOK: false},
			{name: "fractional seconds", header: http.Header{"Retry-After": {"7.5"}}, want: 0, wantOK: false},
			{name: "zero", header: http.Header{"Retry-After": {"0"}}, want: 0, wantOK: false},
			{name: "negative", header: http.Header{"Retry-After": {"-5"}}, want: 0, wantOK: false},
			{name: "expired date", header: http.Header{"Retry-After": {now.Add(-time.Second).UTC().Format(http.TimeFormat)}}, want: 0, wantOK: false},
			{name: "date equals now", header: http.Header{"Retry-After": {now.UTC().Format(http.TimeFormat)}}, want: 0, wantOK: false},
			{name: "seconds overflow", header: http.Header{"Retry-After": {"9223372037"}}, want: 0, wantOK: false},
			{name: "seconds beyond int64", header: http.Header{"Retry-After": {"99999999999999999999"}}, want: 0, wantOK: false},
			{name: "date overflow", header: http.Header{"Retry-After": {"Fri, 31 Dec 9999 23:59:59 GMT"}}, want: 0, wantOK: false},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				got, ok := ParseRetryAfter(tt.header, now)
				if ok != tt.wantOK {
					t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
				}
				if got != tt.want {
					t.Fatalf("delay = %v, want %v", got, tt.want)
				}
			})
		}
	})
}
