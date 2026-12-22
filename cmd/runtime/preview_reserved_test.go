package main

import "testing"

func TestPreviewReservedOddly(t *testing.T) {
	for path, want := range map[string]bool{
		"/a/deck/p/From 18 % to 7 %.dc.html": false, "/50%": false, "/x/__tk/y": false, "/__tk/p/3000/x": false, previewEnterPath: false,
		"/__tk": true, "/__tk/other": true, "/__TK/x": true, "/%5F_tk/x": true, "/%5f%5ftk/7 %": true, "/__tk%2Fx": true,
	} {
		if got := previewReservedOddly(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
}
