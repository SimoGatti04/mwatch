package streamingsync

import (
	"reflect"
	"testing"
)

func TestComputeIntersection(t *testing.T) {
	tests := []struct {
		name  string
		users []UserPref
		want  []string
	}{
		{
			name: "unconfigured users are excluded",
			users: []UserPref{
				{UserID: 1, Configured: true, Providers: []string{"netflix", "prime"}},
				{UserID: 2, Configured: false, Providers: []string{}},
			},
			want: []string{"netflix", "prime"},
		},
		{
			name: "configured with zero services yields empty intersection",
			users: []UserPref{
				{UserID: 1, Configured: true, Providers: []string{"netflix", "prime"}},
				{UserID: 2, Configured: true, Providers: []string{}},
			},
			want: []string{},
		},
		{
			name: "nobody configured yields empty intersection",
			users: []UserPref{
				{UserID: 1, Configured: false, Providers: []string{}},
			},
			want: []string{},
		},
		{
			name: "normal multi-user intersection",
			users: []UserPref{
				{UserID: 1, Configured: true, Providers: []string{"netflix", "prime", "disney"}},
				{UserID: 2, Configured: true, Providers: []string{"prime", "now", "netflix"}},
				{UserID: 3, Configured: false, Providers: []string{}},
			},
			want: []string{"netflix", "prime"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ComputeIntersection(tc.users)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
