package reader

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Tdude/blipwatch/internal/encounters"
	"github.com/Tdude/blipwatch/internal/flow"
	"github.com/Tdude/blipwatch/internal/picture"
	"github.com/Tdude/blipwatch/internal/rules"
)

func num(v float64) *float64 { return &v }

func ship(id string, speed float64, when float64) picture.Blip {
	return picture.Blip{ID: "ship:" + id, Domain: "ship", Name: "NOVAM", Category: "cargo", Lat: 58.9, Lon: 20.5,
		SpeedKmh: num(speed), Course: num(90), Time: when, Status: "under way"}
}

func far(lat, lon float64) float64 { return 15 }

func rule(t *testing.T, id string) []rules.Rule {
	t.Helper()
	for _, r := range rules.Defaults().Rules {
		if r.ID == id {
			return []rules.Rule{r}
		}
	}
	t.Fatalf("no default rule %q", id)
	return nil
}

func has(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Errorf("%q is missing from:\n%s", part, text)
		}
	}
}

func TestBlipFactsStateWhatIsKnownAndTheRule(t *testing.T) {
	grid := flow.New()
	for _, when := range []float64{0, 4000} {
		grid.Add("ship:9", "cargo", picture.Position{Lat: 58.9, Lon: 20.5, SpeedKmh: num(20), Course: num(90), Time: when})
	}
	blip := ship("1", 150, 1000)
	blip.Destination = "FI HEL"
	text := strings.Join(Facts{far, grid}.Blip(blip, rules.Defaults().Rules[:1], 1060, nil), "\n")
	has(t, text, "Time now: 1970-01-01 00:17 UTC.", "NOVAM: a cargo (ship)", "status set by the crew: under way",
		"reported speed 150 km/h (81 knots), which is not physically possible for a ship", "last heard 1 min ago",
		"at least 15 km from the mapped coast (or on land)", "Position 58.900 N, 20.500 E", "faster than 110 km/h", "is a joke",
		"1 passages by moving ships", `destination as typed by the crew: "FI HEL" (Finland)`)
	thin := strings.Join(Facts{func(lat, lon float64) float64 { return 3.26 }, flow.New()}.Blip(ship("1", 20, 1000), nil, 1000, nil), "\n")
	has(t, thin, "Too little history", "matched no rule", "about 3.3 km from the coast")
	quiet := strings.Join(Facts{far, nil}.Blip(ship("1", 20, 4000), rule(t, "gone-quiet"), 10000, nil), "\n")
	has(t, quiet, "0 other ships within 10 km were heard in the last 10 minutes, so coverage here may be thin.", "silent for more than")
}

func TestEncounterFactsForOngoingAndEnded(t *testing.T) {
	encounter := encounters.Shown{A: encounters.Side{ID: "ship:1", Name: "A", Category: "cargo"},
		B: encounters.Side{ID: "ship:2", Name: "B", Category: "cargo"}, Last: 900, Minutes: 15, Lat: 58.9, Lon: 20.5, ClosestM: 40, CoastKm: 15}
	a := ship("1", 20, 900)
	live := strings.Join(Facts{far, flow.New()}.Encounter(encounter, &a, nil, 950), "\n")
	has(t, live, "within 500 m of each other for 15 minutes and are still together", "first guess from the two kinds: none",
		"B: a cargo (no longer on the map)", "Closest distance 40 m.", "Pairs nearer than 2 km to the coast")
	if strings.Contains(live, "less than a minute") {
		t.Error(live)
	}
	has(t, strings.Join(Facts{far, flow.New()}.Encounter(encounter, nil, nil, 5000), "\n"), "ending 1970-01-01 00:15 UTC")
}

func TestMessagesKeepTheRulesInTheSystemPart(t *testing.T) {
	messages := Messages([]string{"A fact.", "Another."}, false)
	has(t, messages[0].Content, "Never say or suggest", "do not contradict it")
	if messages[1].Content != "Facts:\n- A fact.\n- Another." || strings.Contains(messages[0].Content, "@@") || messages[0].Role != "system" {
		t.Errorf("%+v", messages)
	}
	asked := Messages([]string{"A fact."}, true)[0].Content
	has(t, asked, `Start with one line, "Verdict: "`)
	if strings.Contains(asked, "@@") {
		t.Error(asked)
	}
	if verdict, rest := SplitVerdict("**Verdict:** Look, I think\n\nTwo ships. "); verdict != "look" || rest != "Two ships." {
		t.Errorf("%q %q", verdict, rest)
	}
	if verdict, rest := SplitVerdict(" Just words. "); verdict != "" || rest != "Just words." {
		t.Errorf("%q %q", verdict, rest)
	}
}

func TestTheAppsOwnVerdicts(t *testing.T) {
	quiet, near := rule(t, "gone-quiet"), []picture.Blip{}
	for i := range 3 {
		n := ship("n"+string(rune('0'+i)), 10, 9990)
		n.Lon += float64(i) * 0.01
		near = append(near, n)
	}
	silent, moored := ship("1", 20, 4000), ship("1", 20, 4000)
	moored.Status = "moored"
	for _, c := range []struct {
		got, want string
	}{
		{BlipVerdict(ship("1", 150, 1000), nil, 1000, nil), Glitch},
		{BlipVerdict(ship("1", 20, 1000), nil, 1000, nil), Routine},
		{BlipVerdict(silent, quiet, 10000, near), Look},
		{BlipVerdict(silent, quiet, 10000, near[:1]), Unclear},
		{BlipVerdict(silent, quiet, 10000, nil), Routine},
		{BlipVerdict(moored, quiet, 10000, near), Routine},
		{BlipVerdict(ship("1", 20, 1000), rule(t, "my-granny"), 1000, nil), ""},
		{EncounterVerdict(encounters.Shown{CoastKm: 12, Minutes: 45}), Look},
		{EncounterVerdict(encounters.Shown{CoastKm: 12, Minutes: 5}), Unclear},
		{EncounterVerdict(encounters.Shown{CoastKm: 12, Minutes: 45, Likely: "A pilot going aboard or leaving"}), Routine},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
	if Assessment("") != nil || !strings.Contains(Assessment(Look)[0], "own assessment from these facts: look (the usual") {
		t.Error("the assessment sentence")
	}
}

type fakeChat struct {
	mu    sync.Mutex
	reply string
	calls int
	wait  chan struct{}
	err   error
}

func (f *fakeChat) Name() string { return "fake-model" }

func (f *fakeChat) Complete(ctx context.Context, messages []Message) (string, error) {
	if f.wait != nil {
		<-f.wait
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.reply, f.err
}

func TestReaderStripsThinkingRemembersAndReportsAMissingModel(t *testing.T) {
	chat := &fakeChat{reply: "<think>hmm\nwell</think> A ship went fast. Probably a glitch. Nothing here stands out."}
	reader, ctx := New(chat), context.Background()
	text, err := reader.Read(ctx, "k", []string{"f"})
	reader.Read(ctx, "k", []string{"f"})
	if err != nil || text != "A ship went fast. Probably a glitch. Nothing here stands out." || chat.calls != 1 || *reader.Model() != "fake-model" {
		t.Errorf("%q %v, %d calls", text, err, chat.calls)
	}
	var off *Reader
	for _, without := range []*Reader{New(nil), off, New(&fakeChat{reply: "<think>only thoughts</think>"}), New(&fakeChat{err: ErrUnavailable})} {
		if _, err := without.Read(ctx, "k2", []string{"f"}); !errors.Is(err, ErrUnavailable) {
			t.Errorf("no answer, yet: %v", err)
		}
	}
	if New(nil).Model() != nil || off.Model() != nil {
		t.Error("a reader that is off has a model")
	}
	long := New(&fakeChat{reply: strings.Repeat("å", 2000)})
	if text, _ := long.Read(ctx, "k", nil); len([]rune(text)) != maxAnswerChars {
		t.Errorf("%d letters", len([]rune(text)))
	}
	for i := range maxKept + 20 {
		reader.Read(ctx, "more"+string(rune('a'+i%26))+string(rune('a'+i/26)), nil)
	}
	if len(reader.kept) != maxKept || len(reader.order) != maxKept {
		t.Errorf("%d answers kept", len(reader.kept))
	}
}

func TestTheSameQuestionAtOnceIsAskedOnce(t *testing.T) {
	chat := &fakeChat{reply: "An answer.", wait: make(chan struct{})}
	reader := New(chat)
	var asking sync.WaitGroup
	for range 10 {
		asking.Go(func() {
			if text, err := reader.Read(context.Background(), "k", nil); err != nil || text != "An answer." {
				t.Error(text, err)
			}
		})
	}
	gone, leave := context.WithCancel(context.Background())
	leave()
	if _, err := reader.Read(gone, "k", nil); err == nil {
		t.Error("someone who left got an answer")
	}
	time.Sleep(20 * time.Millisecond)
	close(chat.wait)
	asking.Wait()
	if chat.calls != 1 {
		t.Errorf("%d questions to the model", chat.calls)
	}
}

func TestOpenAIChatAsksAndNeverTellsTheKey(t *testing.T) {
	var sent map[string]any
	var header string
	reply := `{"choices": [{"message": {"content": "Hello."}}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		json.Unmarshal(body, &sent)
		header = r.Header.Get("Authorization")
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, reply)
	}))
	defer server.Close()
	chat := OpenAIChat{URL: server.URL + "/v1/", Model: "m", Key: "sekrit-key"}
	text, err := chat.Complete(context.Background(), Messages([]string{"f"}, false))
	if err != nil || text != "Hello." || header != "Bearer sekrit-key" || sent["model"] != "m" || sent["max_tokens"] != 2500.0 ||
		len(sent["messages"].([]any)) != 2 {
		t.Errorf("%q %v %v", text, err, sent)
	}
	for _, bad := range []string{`{"choices": []}`, `nonsense`, `{"choices": [{"message": {}}]}`} {
		reply = bad
		if _, err := chat.Complete(context.Background(), nil); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "sekrit") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	for _, broken := range []OpenAIChat{{URL: server.URL + "/elsewhere", Model: "m", Key: "sekrit-key"}, {URL: "http://127.0.0.1:1/v1", Key: "sekrit-key"}} {
		if _, err := broken.Complete(context.Background(), nil); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "sekrit") {
			t.Errorf("%v", err)
		}
	}
}

func TestSettings(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(name string) string { return values[name] }
	}
	if chat := FromSettings(env(nil)).(OpenAIChat); chat.URL != DefaultURL || chat.Model != DefaultModel || chat.Key != "" {
		t.Errorf("%+v", chat)
	}
	set := FromSettings(env(map[string]string{"BLIPWATCH_LLM_URL": "http://box:1/v1", "BLIPWATCH_LLM_MODEL": "big", "BLIPWATCH_LLM_KEY": "k"}))
	if set.(OpenAIChat) != (OpenAIChat{URL: "http://box:1/v1", Model: "big", Key: "k"}) {
		t.Errorf("%+v", set)
	}
	for _, off := range []string{"0", " Off ", "false", "no"} {
		if FromSettings(env(map[string]string{"BLIPWATCH_LLM": off})) != nil {
			t.Errorf("%q did not switch the reader off", off)
		}
	}
}
