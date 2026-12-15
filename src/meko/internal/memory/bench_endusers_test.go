//go:build bench

package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// context_search for an app that keeps many end users in one datapack: make bench-endusers. Each
// end user has a memory and a conversation turn (the question, answered) on the same topics, with a value of their own
// ("My deploy region is ..."), so every other end user's row on a topic is as near the query as
// the asker's. Each query asks one end user's topic and counts what comes back:
//
//   - unfiltered: what context_search returns as it is (every end user's rows);
//   - post-filtered: those, keeping only the asker's, which is all an app can do without filters
//     (at limit 10, and at limit 50, fetching more to keep more);
//   - filtered: context_search with filters {"end_user_id": <asker>}, where the build has them
//     (withEndUser).
//
// It runs on any build: on one without filters the filtered mode is skipped, so the same file
// measures before and after a change.
const (
	euLimit = 10
	euWide  = 50
	euNotes = 50 // each end user's memories on other things
)

var euWords = strings.Fields("backup rollback schema migration index cluster replica latency budget review " +
	"token storage cache queue worker retry timeout network zone tenant upload vector keyword score " +
	"socket process restart signal log metric alert incident release invoice contract roadmap hiring " +
	"budget offsite expense badge parking lunch travel visa laptop monitor headset printer")

// euTopic is one topic every end user has a value for.
type euTopic struct {
	memory, turn, query string // the memory and the agent's answer: %s is the end user's value. A
	// turn is searchable from 40 characters, so the answer gets a sentence more.
	values []string
}

var euTopics = []euTopic{
	{"My deploy region is %s.", "You deploy to %s.", "Which region do I deploy to?",
		strings.Fields("us-east-1 us-east-2 us-west-1 us-west-2 eu-west-1 eu-west-2 eu-west-3 eu-central-1 " +
			"eu-north-1 ap-south-1 ap-southeast-1 ap-southeast-2 ap-northeast-1 ap-northeast-2 ca-central-1 " +
			"sa-east-1 me-south-1 af-south-1 ap-east-1 eu-south-1")},
	{"My preferred editor is %s.", "You use %s.", "What editor do I use?",
		strings.Fields("vim neovim emacs vscode zed helix sublime nano kakoune intellij goland pycharm " +
			"webstorm eclipse xcode atom micro acme notepad++ textmate")},
	{"I'm on call for the %s service.", "You're on call for %s.", "Which service am I on call for?",
		strings.Fields("billing search checkout payments ledger auth gateway inventory shipping catalog " +
			"pricing reviews notifications analytics reporting identity storage scheduler mailer exports")},
	{"My database is %s.", "Your app uses %s.", "Which database does my app use?",
		strings.Fields("postgres mysql yugabytedb cockroachdb mongodb cassandra redis dynamodb sqlite " +
			"mariadb oracle spanner aurora clickhouse elasticsearch neo4j couchdb influxdb tidb scylladb")},
	{"My team's standup is at %s.", "Your team's standup is at %s.", "When is my team's standup?",
		strings.Fields("8:00 8:15 8:30 8:45 9:00 9:15 9:30 9:45 10:00 10:15 10:30 10:45 11:00 11:15 " +
			"11:30 13:00 13:30 14:00 14:30 15:00")},
	{"My laptop runs %s.", "Your laptop runs %s.", "What OS is on my laptop?",
		strings.Fields("macos-15 macos-14 ubuntu-24.04 ubuntu-22.04 fedora-41 fedora-40 debian-12 arch " +
			"windows-11 windows-10 popos-22.04 mint-22 nixos-24.11 opensuse-tumbleweed manjaro elementary-8 " +
			"freebsd-14 chromeos alpine-3.20 gentoo")},
	{"My manager is %s.", "Your manager is %s.", "Who is my manager?",
		strings.Fields("Alice Bob Carol Dave Erin Frank Grace Heidi Ivan Judy Mallory Niaj Olivia Peggy " +
			"Rupert Sybil Trent Victor Walter Yvonne")},
	{"My build tool is %s.", "Your project builds with %s.", "Which build tool does my project use?",
		strings.Fields("make bazel gradle maven cmake ninja meson buck pants sbt cargo npm yarn pnpm " +
			"webpack vite esbuild rollup turborepo nx")},
}

// euRow is one end user's row on one topic: its memory's id and its conversation.
type euRow struct {
	memoryID, conversationID string
}

type euResult struct {
	User, Topic, Mode string
	Ms                float64
	Memories          int  // memories in the reply, after any post-filter
	OwnMemories       int  // of those, the asker's
	Others            int  // other end users' memories and conversation hits in the reply
	MemoryFound       bool // the asker's memory on the topic is in the reply
	TurnFound         bool // a conversation hit from the asker's conversation on the topic
}

func TestContextSearchEndUsers(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, realEmbedder)
	waitReranker(t, h)

	nUsers := 20
	if n, err := strconv.Atoi(os.Getenv("MEKO_ENDUSERS_USERS")); err == nil && n > 0 {
		nUsers = n
	}
	users := make([]string, nUsers)
	for i := range users {
		users[i] = fmt.Sprintf("u%02d", i+1)
	}
	owner := map[string]string{} // a memory's or a conversation's id: its end user
	rows := map[[2]string]euRow{}
	start := time.Now()
	for ui, u := range users {
		for ti, tp := range euTopics {
			v := tp.values[ui%len(tp.values)] // past 20 end users, a value comes again with a suffix
			if ui >= len(tp.values) {
				v = fmt.Sprintf("%s-%d", v, ui/len(tp.values))
			}
			added, err := h.svc.AddMemory(ctx, AddMemory{DatapackID: h.dp, AgentID: "bench",
				Text: fmt.Sprintf(tp.memory, v), Metadata: map[string]any{"end_user_id": u}})
			if err != nil || len(added) != 1 {
				t.Fatalf("add %s/%d: %v %v", u, ti, added, err)
			}
			c, err := h.svc.CreateConversation(ctx, CreateConversation{DatapackID: h.dp, AgentID: "bench",
				SessionID: u + "-" + fmt.Sprint(ti), Title: u + " topic " + fmt.Sprint(ti),
				Metadata: map[string]any{"end_user_id": u}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = h.svc.AddMessage(ctx, AddMessage{DatapackID: h.dp, ConversationID: c.ID, AgentID: "bench",
				Input:  tp.query,
				Output: fmt.Sprintf(tp.turn, v) + " That's from your notes earlier in this project."}); err != nil {
				t.Fatal(err)
			}
			owner[added[0].ID], owner[c.ID] = u, u
			rows[[2]string{u, fmt.Sprint(ti)}] = euRow{memoryID: added[0].ID, conversationID: c.ID}
		}
		// Notes on other things, so the datapack isn't only the topics asked about.
		for n := range euNotes {
			w := euWords[(ui*euNotes+n)%len(euWords)]
			added, err := h.svc.AddMemory(ctx, AddMemory{DatapackID: h.dp, AgentID: "bench",
				Text: fmt.Sprintf("Note %d: remember to check the %s %s before the %s.", n, w,
					euWords[(n*7+ui)%len(euWords)], euWords[(n*13+ui*3)%len(euWords)]),
				Metadata: map[string]any{"end_user_id": u}})
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range added {
				owner[a.ID] = u
			}
		}
	}
	if err := h.svc.EmbedPending(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("loaded %d end users x %d topics (a memory and a conversation each) in %s", nUsers, len(euTopics),
		time.Since(start).Round(time.Millisecond))

	type mode struct {
		name   string
		limit  int
		post   bool // keep only the asker's rows, as an app without filters has to
		filter bool
	}
	modes := []mode{{"unfiltered", euLimit, false, false}, {"post-filtered", euLimit, true, false},
		{"post-filtered-50", euWide, true, false}, {"filtered", euLimit, false, true}}
	var probe ContextSearch
	if !withEndUser(&probe, "x") {
		modes = modes[:3]
		t.Log("this build has no filters: the filtered mode is skipped")
	}

	// A warm-up search, so the first one doesn't time the model's loading.
	if _, err := h.svc.ContextSearch(ctx, ContextSearch{DatapackID: h.dp, Query: "warm up", Limit: euLimit,
		Memory: true, Conversation: true}); err != nil {
		t.Fatal(err)
	}
	results := make([]euResult, 0, len(modes)*len(users)*len(euTopics))
	for _, m := range modes {
		for _, u := range users {
			for ti, tp := range euTopics {
				r := ContextSearch{DatapackID: h.dp, AgentID: "bench", ConversationID: "bench-asker",
					Query: tp.query, Limit: m.limit, Memory: true, Conversation: true}
				if m.filter {
					withEndUser(&r, u)
				}
				began := time.Now()
				res, err := h.svc.ContextSearch(ctx, r)
				ms := float64(time.Since(began).Microseconds()) / 1000
				if err != nil {
					t.Fatalf("%s %s: %v", m.name, tp.query, err)
				}
				row := rows[[2]string{u, fmt.Sprint(ti)}]
				out := euResult{User: u, Topic: fmt.Sprint(ti), Mode: m.name, Ms: ms}
				kept := 0
				for _, mem := range res.Memory {
					mine := owner[mem.ID] == u
					if m.post && !mine {
						continue
					}
					if kept++; kept > euLimit { // what the app shows: at most the limit it wanted
						break
					}
					out.Memories++
					if mine {
						out.OwnMemories++
					} else {
						out.Others++
					}
					out.MemoryFound = out.MemoryFound || mem.ID == row.memoryID
				}
				if res.Conversation != nil {
					for _, hit := range res.Conversation.Hits {
						mine := owner[hit.ConversationID] == u
						if m.post && !mine {
							continue
						}
						if !mine {
							out.Others++
						}
						out.TurnFound = out.TurnFound || hit.ConversationID == row.conversationID
					}
				}
				results = append(results, out)
			}
		}
	}

	names := make([]string, 0, len(modes))
	for _, m := range modes {
		names = append(names, m.name)
	}
	report := euReport(t, names, results)
	if p := os.Getenv("MEKO_ENDUSERS_OUT"); p != "" {
		b, _ := json.MarshalIndent(map[string]any{"users": nUsers, "topics": len(euTopics), "limit": euLimit,
			"summary": report, "results": results}, "", "  ")
		if err := os.WriteFile(p, b, 0o600); err != nil { //nolint:gosec // the developer's own make argument
			t.Fatal(err)
		}
	}
}

// euReport prints and returns each mode's means and latency percentiles.
func euReport(t *testing.T, modes []string, rs []euResult) map[string]map[string]float64 {
	t.Helper()
	out := map[string]map[string]float64{}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%-18s %6s %8s %8s %8s %8s %8s %8s %8s\n", "mode", "n", "mem@q", "turn@q",
		"mems", "own", "others", "p50 ms", "p95 ms")
	for _, m := range modes {
		var n, memF, turnF, mems, own, others float64
		var lat []float64
		for _, r := range rs {
			if r.Mode != m {
				continue
			}
			n++
			if r.MemoryFound {
				memF++
			}
			if r.TurnFound {
				turnF++
			}
			mems += float64(r.Memories)
			own += float64(r.OwnMemories)
			others += float64(r.Others)
			lat = append(lat, r.Ms)
		}
		if n == 0 {
			continue
		}
		sort.Float64s(lat)
		pct := func(p float64) float64 { return lat[int(p*float64(len(lat)-1))] }
		s := map[string]float64{"n": n, "memory_found": memF / n, "turn_found": turnF / n,
			"memories": mems / n, "own_memories": own / n, "others": others / n, "p50_ms": pct(0.5),
			"p95_ms": pct(0.95)}
		out[m] = s
		fmt.Fprintf(&b, "%-18s %6.0f %8.2f %8.2f %8.1f %8.1f %8.1f %8.1f %8.1f\n", m, n, s["memory_found"],
			s["turn_found"], s["memories"], s["own_memories"], s["others"], s["p50_ms"], s["p95_ms"])
	}
	t.Log(b.String())
	return out
}
