package compositor

import (
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

func TestStageSize(t *testing.T) {
	for _, test := range []struct {
		cols, rows, left, top, width, height int
		fits                                 bool
	}{
		{109, 8, 0, 1, 109, 5, true},
		{110, 8, 29, 1, 81, 5, true},
		{161, 7, 29, 0, 132, 5, true},
		{162, 7, 29, 0, 100, 5, true},
		{20, 7, 0, 0, 20, 5, true},
		{19, 7, 0, 0, 19, 5, false},
		{20, 6, 0, 0, 20, 4, false},
		{20, 5, 0, 0, 20, 3, false},
	} {
		left, top, width, height := StageSize(test.cols, test.rows, 1)
		if left != test.left || top != test.top || width != test.width || height != test.height || terminal.ValidSize(width, height) != test.fits {
			t.Errorf("%dx%d: got (%d,%d) %dx%d, want (%d,%d) %dx%d, fits %t",
				test.cols, test.rows, left, top, width, height, test.left, test.top, test.width, test.height, test.fits)
		}
	}
}
