package main

import "testing"

func TestSelectBaselineTag(t *testing.T) {
	cases := []struct {
		name    string
		tags    []string
		prefix  string
		exclude string
		want    string
	}{
		{
			name:    "the tagged candidate is excluded and the previous stable tag wins",
			tags:    []string{"v0.4.2", "v0.4.1", "v0.4.0"},
			prefix:  "v",
			exclude: "v0.4.2",
			want:    "v0.4.1",
		},
		{
			name:   "a prerelease lookalike is ignored",
			tags:   []string{"v0.5.0-rc1"},
			prefix: "v",
			want:   "",
		},
		{
			name:   "a suffixed tag is ignored",
			tags:   []string{"v0.4.1-notes"},
			prefix: "v",
			want:   "",
		},
		{
			name:   "no tags yields the empty tag",
			prefix: "v",
			want:   "",
		},
		{
			name:    "an adapter prefix selects only that module",
			tags:    []string{"v0.4.1", "adapter/httpapi/v0.1.1", "adapter/httpapi/v0.1.0"},
			prefix:  "adapter/httpapi/v",
			exclude: "adapter/httpapi/v0.1.1",
			want:    "adapter/httpapi/v0.1.0",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectBaselineTag(tc.tags, tc.prefix, tc.exclude); got != tc.want {
				t.Fatalf("selectBaselineTag(%v, %q, %q) = %q, want %q", tc.tags, tc.prefix, tc.exclude, got, tc.want)
			}
		})
	}
}
