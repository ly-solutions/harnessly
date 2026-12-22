package design

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSlideMeta(t *testing.T) {
	html := `<!doctype html>
<html>
<body>
  <x-dc>
    <section class="slide" data-transition="slide">
      <h1>Постоянный заголовок</h1>
      <div data-step="1" data-motion="fade" data-step-label="Выручка">47,8 млн</div>
      <p data-step="1" data-motion="fade">Подпись к выручке</p>
      <div data-step="3" data-motion="rise" data-block="Аудитория">120 тыс.</div>
      <!-- <div data-step="2">Комментарий не считается</div> -->
      <script>const x = '<div data-step="9">ignored</div>';</script>
    </section>
  </x-dc>
</body>
</html>`

	steps, transition := ParseSlideMeta(html)
	if transition != "slide" {
		t.Fatalf("transition = %q, want %q", transition, "slide")
	}
	if len(steps) != 2 {
		t.Fatalf("len(steps) = %d, want 2: %+v", len(steps), steps)
	}
	if steps[0].N != 1 || steps[0].Label != "Выручка" || steps[0].Motion != "fade" || steps[0].Count != 2 {
		t.Fatalf("steps[0] = %+v, want N=1 Label=Выручка Motion=fade Count=2", steps[0])
	}
	if steps[1].N != 3 || steps[1].Label != "Аудитория" || steps[1].Motion != "rise" || steps[1].Count != 1 {
		t.Fatalf("steps[1] = %+v, want N=3 Label=Аудитория Motion=rise Count=1", steps[1])
	}
}

func TestParseSlideMetaNoStepsOrInvalidTransition(t *testing.T) {
	html := `<section data-transition="bogus"><h1>Plain slide</h1></section>`
	steps, transition := ParseSlideMeta(html)
	if len(steps) != 0 {
		t.Fatalf("expected 0 steps, got %+v", steps)
	}
	if transition != "" {
		t.Fatalf("expected empty transition for invalid value, got %q", transition)
	}
}

func TestClientDeckStepMotionRules(t *testing.T) {
	for _, name := range []string{"client.js", "client.ru.js"} {
		data, err := os.ReadFile(filepath.Join("texts", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(data)
		checks := []string{
			"function deckStepValues()",
			"function deckTransition()",
			"[data-step]:not([data-step-on]){opacity:0 !important;visibility:hidden !important;pointer-events:none !important;animation:none !important",
			`[data-step][data-step-on][data-motion="fade"]`,
			`[data-motion="fade"]:not([data-step])`,
			"[data-motion]:not([data-step]){opacity:1 !important}",
		}
		for _, want := range checks {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing expected rule %q", name, want)
			}
		}
	}
}
