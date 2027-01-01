package unlock

import (
	"github.com/tarikbc/KnurlOS/internal/look"
	"testing"
)

func TestTwoMissingRequireThreeVerifiedCopies(t *testing.T) {
	root, _, _ := layout(t, 3)
	p, err := Discover(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	only := []look.Volume{p.Members[0].Volume}
	for _, proof := range []struct {
		value string
		want  bool
	}{{p.proof, false}, {p.proof + ":2", true}, {p.proof + ":3", false}, {"", false}} {
		put(t, root, "var/lib/knurlos-open/mirror", proof.value)
		got, err := inspect(root, p.Config, p.Boot, only, nil)
		if err != nil || got.Degraded != proof.want || got.Missing != 2 {
			t.Fatal(got.Missing, got.Degraded, err)
		}
		none, err := inspect(root, p.Config, p.Boot, nil, nil)
		if err != nil || none.Degraded {
			t.Fatal("no surviving disk")
		}
	}
}
