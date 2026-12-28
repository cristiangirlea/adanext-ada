package schedule

import (
	"testing"
	"time"
)

func TestNextDaySelectors(t *testing.T) {
	after := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC) // Monday
	for _, tc := range []struct{ spec, want string }{
		{"0 0 */1 * 1", "2024-01-08"},
		{"0 0 1 * */1", "2024-02-01"},
		{"0 0 */01 * 7", "2024-01-07"},
		{"0 0 15 * */001", "2024-01-15"},
		// Subsets, explicit ranges and lists still use the either-day rule.
		{"0 0 */2 * 0", "2024-01-03"},
		{"0 0 15 * */2", "2024-01-02"},
		{"0 0 1-31 * 1", "2024-01-02"},
		{"0 0 15 * */1,3", "2024-01-02"},
	} {
		t.Run(tc.spec, func(t *testing.T) {
			got, err := Next(tc.spec, after)
			if err != nil || got.Format(time.DateOnly) != tc.want {
				t.Fatalf("got %v, %v; want %s", got, err, tc.want)
			}
		})
	}
}
