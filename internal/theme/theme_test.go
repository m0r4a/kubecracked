package theme

import "testing"

func TestSpent(t *testing.T) {
	for secs, want := range map[int]string{0: "0s", 59: "59s", 60: "1m", 3599: "59m", 3600: "1h 00m", 3900: "1h 05m", 90000: "25h 00m"} {
		if got := Spent(secs); got != want {
			t.Errorf("Spent(%d) = %q; want %q", secs, got, want)
		}
	}
}
