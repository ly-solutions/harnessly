package keymaterial

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestDeploymentKeyCompatibility(t *testing.T) {
	// Public, deterministic test input. Expected bytes are from the existing v1 format.
	for _, tc := range []struct {
		derive func(string) ([]byte, error)
		want   string
	}{
		{Master, "2d5e7f6da8cf4af7d80501b7bd43263e56e66e8237f9ab8f2d130b58f3f7dc83"},
		{AppSeed, "aae7bff40ce4069bc942b533bb2163dc407d2ab86ad5e5bfb7e775ed27e5759b"},
	} {
		got, err := tc.derive(strings.Repeat("x", 32))
		if err != nil || hex.EncodeToString(got) != tc.want {
			t.Fatal("incompatible deployment key")
		}
		if _, err := tc.derive(strings.Repeat("x", 31)); err == nil {
			t.Fatal("accepted short input")
		}
	}
}
