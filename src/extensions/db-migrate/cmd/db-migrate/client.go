package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/config"
	"github.com/yugabyte/meko/src/extensions/db-migrate/internal/mf"
)

// api talks to the running server over its unix socket.
type api struct {
	cfg   config.Config
	actor string
	http  *http.Client
}

func newAPI(cfg config.Config, actor string) *api {
	return &api{cfg: cfg, actor: actor, http: &http.Client{Timeout: 10 * time.Minute, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", cfg.Socket())
		}}}}
}

func (a *api) do(method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://factory"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-MF-Actor", a.actor)
	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("the factory server isn't answering (meko db-migrate start): %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s", e.Error)
		}
		return fmt.Errorf("%s %s: %s", method, path, raw)
	}
	if out == nil {
		return nil
	}
	if p, ok := out.(*json.RawMessage); ok {
		*p = raw
		return nil
	}
	return json.Unmarshal(raw, out)
}

// flags splits --name value pairs (and bare --switches) from positional arguments.
func flags(args []string, switches ...string) (map[string]string, []string) {
	isSwitch := map[string]bool{}
	for _, s := range switches {
		isSwitch[s] = true
	}
	f := map[string]string{}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "--") {
			k := strings.TrimPrefix(a, "--")
			if v, ok := strings.CutPrefix(k, ""); ok && strings.Contains(v, "=") {
				kk, vv, _ := strings.Cut(v, "=")
				f[kk] = vv
				continue
			}
			if isSwitch[k] || i+1 >= len(args) {
				f[k] = "true"
				continue
			}
			i++
			f[k] = args[i]
			continue
		}
		pos = append(pos, a)
	}
	return f, pos
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func result(raw json.RawMessage) {
	var r map[string]any
	if json.Unmarshal(raw, &r) == nil {
		if s, ok := r["result"].(string); ok {
			fmt.Println(s)
			return
		}
	}
	fmt.Println(string(raw))
}

func runClient(cfg config.Config, cmd string, args []string) error {
	actor := os.Getenv("DB_MIGRATE_ACTOR")
	if actor == "" {
		actor = "person:" + mf.Approver()
	}
	a := newAPI(cfg, actor)
	f, pos := flags(args, "all", "seed", "yes", "json")
	var raw json.RawMessage
	// --project names the project a command is about. With one project it can be left out; with
	// several, the server says which exist.
	project := f["project"]
	pq := "&project=" + url.QueryEscape(project)
	switch cmd {
	case "project":
		sub := "list"
		if len(pos) > 0 {
			sub = pos[0]
		}
		switch sub {
		case "create":
			if len(pos) != 2 {
				return fmt.Errorf("project create NAME [--copy-policy-from PROJECT]")
			}
			if err := a.do("POST", "/api/projects", map[string]any{"name": pos[1], "copy_from": f["copy-policy-from"]}, &raw); err != nil {
				return err
			}
			result(raw)
		case "list":
			var ps []struct {
				Name      string `json:"name"`
				Fleets    int    `json:"fleets"`
				Databases int    `json:"databases"`
				Reviews   int    `json:"open_reviews"`
				Gaps      int    `json:"open_gaps"`
				Held      int    `json:"held"`
			}
			if err := a.do("GET", "/api/projects", nil, &ps); err != nil {
				return err
			}
			if f["json"] == "true" {
				printJSON(ps)
				return nil
			}
			if len(ps) == 0 {
				fmt.Println("No projects yet. Create one: meko db-migrate project create NAME")
				return nil
			}
			w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
			fmt.Fprintln(w, "PROJECT\tFLEETS\tDATABASES\tWAITING FOR YOU")
			for _, p := range ps {
				fmt.Fprintf(w, "%s\t%d\t%d\t%d\n", p.Name, p.Fleets, p.Databases, p.Reviews+p.Gaps+p.Held)
			}
			return w.Flush()
		case "delete":
			if len(pos) != 2 {
				return fmt.Errorf("project delete --yes NAME")
			}
			if f["yes"] != "true" {
				return fmt.Errorf("this deletes project %s, its datapacks and its databases in Meko Cloud; pass --yes", pos[1])
			}
			if err := a.do("DELETE", "/api/projects/"+url.PathEscape(pos[1]), nil, &raw); err != nil {
				return err
			}
			var r struct{ Result string }
			_ = json.Unmarshal(raw, &r)
			lines := strings.Split(strings.TrimSpace(r.Result), "\n")
			fmt.Println(lines[len(lines)-1])
		default:
			return fmt.Errorf("project create NAME | project list | project delete --yes NAME")
		}
	case "board":
		var ms []map[string]any
		if err := a.do("GET", "/api/migrations?fleet="+url.QueryEscape(f["fleet"])+pq, nil, &ms); err != nil {
			return err
		}
		if f["json"] == "true" {
			printJSON(ms)
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
		fmt.Fprintln(w, "MIGRATION\tCLASS\tSTATUS\tSTAGES (assess plan translate test apply migrate verify)\tREVIEWS\tTASKS\tNOTE")
		for _, m := range ms {
			var p []string
			for _, x := range m["pips"].([]any) {
				p = append(p, map[string]string{"done": "■", "running": "▶", "waiting": "◆", "failed": "✗", "todo": "·", "skipped": "–"}[x.(string)])
			}
			note, _ := m["last_error"].(string)
			if note == "" {
				switch m["waits_for"] {
				case "link":
					note = "test waits for Meko Cloud: link it"
				case "cores":
					note = "test waits for Postgres cores"
				default:
					note, _ = m["waiting_for"].(string)
				}
			}
			if fin, _ := m["finished"].(bool); fin && note == "" && m["status"] == "APPLIED" {
				note = "schema applied: finished (read from schema files, no data)"
			}
			if len(note) > 60 {
				note = note[:57] + "..."
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%v\t%v\t%s\n", m["id"], m["class"], m["status"], strings.Join(p, " "), m["open_reviews"], m["open_tasks"], note)
		}
		return w.Flush()
	case "submit":
		fleet := f["fleet"]
		var items []map[string]any
		if f["db"] != "" {
			for _, db := range strings.Split(f["db"], ",") {
				db, name, _ := strings.Cut(strings.TrimSpace(db), ":") // DB or DB:migration_name
				items = append(items, map[string]any{"fleet": fleet, "kind": f["kind"], "connection": f["connection"], "database": db, "name": name})
			}
		}
		if f["sample"] != "" {
			items = append(items, map[string]any{"fleet": fleet, "sample": f["sample"]})
		}
		dirs := pos
		if f["dir"] != "" {
			dirs = append([]string{f["dir"]}, dirs...)
		}
		for _, d := range dirs {
			if abs, err := filepath.Abs(d); err == nil && !strings.HasPrefix(d, "~") {
				d = abs // the server resolves paths from its own folder (and expands a quoted ~ itself)
			}
			items = append(items, map[string]any{"fleet": fleet, "dir": d})
		}
		if f["target"] != "" {
			return fmt.Errorf("submit takes no --target: every migration goes to Meko Cloud's Postgres, in a cluster the factory makes")
		}
		if err := a.do("POST", "/api/migrations", map[string]any{"project": project, "items": items}, &raw); err != nil {
			return err
		}
		if f["json"] == "true" {
			fmt.Println(string(raw))
			return nil
		}
		var sub struct {
			Submitted []string `json:"submitted"`
			Note      string   `json:"note"`
		}
		_ = json.Unmarshal(raw, &sub)
		noun := "databases"
		if len(sub.Submitted) == 1 {
			noun = "database"
		}
		fmt.Printf("Submitted %d source %s to fleet %s\n", len(sub.Submitted), noun, fleet)
		if sub.Note != "" {
			fmt.Println(sub.Note)
		}
	case "show":
		if len(pos) < 1 {
			return fmt.Errorf("show FLEET/NAME")
		}
		if err := a.do("GET", "/api/migrations/"+pos[0], nil, &raw); err != nil {
			return err
		}
		fmt.Println(string(raw))
	case "log":
		if len(pos) < 1 {
			return fmt.Errorf("log FLEET/NAME")
		}
		var c struct {
			Title string `json:"Title"`
			Turns []struct {
				Input, Output string
			} `json:"Turns"`
		}
		if err := a.do("GET", "/api/migrations/"+pos[0]+"/trace", nil, &c); err != nil {
			return err
		}
		fmt.Printf("# %s\n\n", c.Title)
		for i, t := range c.Turns {
			fmt.Printf("── %d. %s\n%s\n\n", i+1, t.Input, t.Output)
		}
	case "tasks":
		sub := "list"
		if len(pos) > 0 {
			sub = pos[0]
		}
		switch sub {
		case "list":
			var ts []map[string]any
			if err := a.do("GET", "/api/tasks?status="+url.QueryEscape(f["status"])+pq, nil, &ts); err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tKIND\tSTATUS\tMIGRATION\tPURPOSE\tANSWERED BY")
			for _, t := range ts {
				fmt.Fprintf(w, "%v\t%v\t%v\t%v\t%v\t%v\n", t["id"], t["kind"], t["status"], t["migration_id"], t["purpose"], t["answered_identity"])
			}
			return w.Flush()
		case "show":
			if len(pos) != 2 {
				return fmt.Errorf("tasks show ID")
			}
			if err := a.do("GET", "/api/tasks/"+url.PathEscape(pos[1]), nil, &raw); err != nil {
				return err
			}
			fmt.Println(string(raw))
		case "answer":
			if len(pos) < 3 {
				return fmt.Errorf("tasks answer ID FILE (the JSON answer)")
			}
			b, err := os.ReadFile(pos[2])
			if err != nil {
				return err
			}
			if err := a.do("POST", "/api/tasks/"+url.PathEscape(pos[1])+"/answer", map[string]any{"answer": string(b)}, &raw); err != nil {
				return err
			}
			result(raw)
		default:
			return fmt.Errorf("tasks list|show|answer")
		}
	case "review":
		sub := "list"
		if len(pos) > 0 {
			sub = pos[0]
		}
		switch sub {
		case "list":
			var rs []map[string]any
			st := f["status"]
			if st == "" {
				st = "open"
			}
			if st == "all" {
				st = ""
			}
			if err := a.do("GET", "/api/reviews?status="+st+"&fleet="+url.QueryEscape(f["fleet"])+pq, nil, &rs); err != nil {
				return err
			}
			w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
			fmt.Fprintln(w, "ID\tMIGRATION\tOBJECT\tKIND\tSTATUS\tTEST")
			for _, r := range rs {
				p, _ := r["proposal"].(map[string]any)
				test := fmt.Sprint(p["test_result"])
				if len(test) > 50 {
					test = test[:47] + "..."
				}
				fmt.Fprintf(w, "%v\t%v\t%v\t%v\t%v\t%s\n", r["id"], r["migration_id"], r["object"], r["kind"], r["status"], test)
			}
			return w.Flush()
		case "show":
			if len(pos) != 2 {
				return fmt.Errorf("review show ID")
			}
			if err := a.do("GET", "/api/reviews/"+url.PathEscape(pos[1]), nil, &raw); err != nil {
				return err
			}
			fmt.Println(string(raw))
		case "accept", "edit", "reject":
			if len(pos) < 2 {
				return fmt.Errorf("review %s ID", sub)
			}
			sql := f["sql"]
			if f["file"] != "" {
				b, err := os.ReadFile(f["file"])
				if err != nil {
					return err
				}
				sql = string(b)
			}
			for _, id := range pos[1:] {
				if err := a.do("POST", "/api/reviews/"+url.PathEscape(id)+"/decide", map[string]any{"action": sub, "sql": sql, "note": f["note"]}, &raw); err != nil {
					return err
				}
				result(raw)
			}
		default:
			return fmt.Errorf("review list|show|accept|edit|reject")
		}
	case "rules":
		var ls []map[string]any
		q := "/api/rules?fleet=" + url.QueryEscape(f["fleet"]) + pq
		if f["seed"] == "true" {
			q += "&seeds=1"
		}
		if err := a.do("GET", q, nil, &ls); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
		fmt.Fprintln(w, "SIGNATURE\tSCOPE\tSOURCE\tFROM\tMEMORY ID\tPROMOTED TO")
		for _, l := range ls {
			fmt.Fprintf(w, "%v\t%v\t%v\t%v\t%v\t%v\n", l["Sig"], l["Scope"], l["Source"], l["MigrationID"], l["MemoryID"], l["Superseded"])
		}
		return w.Flush()
	case "rule":
		if len(pos) != 1 {
			return fmt.Errorf("rule SIG")
		}
		if err := a.do("GET", "/api/rules/"+url.PathEscape(pos[0]), nil, &raw); err != nil {
			return err
		}
		fmt.Println(string(raw))
	case "promote":
		if f["fleet"] == "" {
			return fmt.Errorf("promote --to fleet|global --fleet F (--all | ID…): which fleet?")
		}
		if err := a.do("POST", "/api/rules/promote", map[string]any{"to": f["to"], "fleet": f["fleet"], "ids": pos, "all": f["all"] == "true"}, &raw); err != nil {
			return err
		}
		result(raw)
	case "release":
		if err := a.do("POST", "/api/release", map[string]any{"project": project, "fleet": f["fleet"], "ids": pos}, &raw); err != nil {
			return err
		}
		result(raw)
	case "connection":
		if len(pos) != 1 {
			return fmt.Errorf("connection FLEET/NAME")
		}
		var c struct {
			URL string `json:"url"`
		}
		if err := a.do("GET", "/api/migrations/"+pos[0]+"/connection", nil, &c); err != nil {
			return err
		}
		fmt.Println(c.URL)
	case "delete-cluster":
		if len(pos) == 0 {
			return fmt.Errorf("delete-cluster --yes FLEET…")
		}
		if f["yes"] != "true" {
			return fmt.Errorf("delete-cluster deletes the fleet's target cluster and every database migrated into it; add --yes to go ahead")
		}
		for _, id := range pos {
			if err := a.do("POST", "/api/fleets/"+url.PathEscape(id)+"/cluster/delete", nil, &raw); err != nil {
				return err
			}
			result(raw)
		}
	case "retry", "cancel":
		for _, id := range pos {
			if err := a.do("POST", "/api/migrations/"+id+"/"+cmd, nil, &raw); err != nil {
				return err
			}
			result(raw)
		}
	case "policy":
		if len(pos) > 0 && pos[0] == "set" {
			if len(pos) != 3 {
				return fmt.Errorf("policy set [--scope org|fleet] [--fleet F] PATH VALUE")
			}
			if err := a.do("POST", "/api/policy", map[string]any{"scope": f["scope"], "project": project, "fleet": f["fleet"], "path": pos[1], "value": pos[2]}, &raw); err != nil {
				return err
			}
			result(raw)
			return nil
		}
		if err := a.do("GET", "/api/policy?fleet="+url.QueryEscape(f["fleet"])+pq, nil, &raw); err != nil {
			return err
		}
		fmt.Println(string(raw))
	case "gaps":
		if len(pos) > 0 && pos[0] == "report" {
			var r struct{ Markdown string }
			if err := a.do("GET", "/api/gaps/report?fleet="+url.QueryEscape(f["fleet"])+pq, nil, &r); err != nil {
				return err
			}
			fmt.Print(r.Markdown)
			return nil
		}
		var gs []map[string]any
		if err := a.do("GET", "/api/gaps?status="+url.QueryEscape(f["status"])+"&fleet="+url.QueryEscape(f["fleet"])+pq, nil, &gs); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
		fmt.Fprintln(w, "KEY\tSTATUS\tCOUNT\tMIGRATIONS")
		for _, g := range gs {
			fmt.Fprintf(w, "%v\t%v\t%v\t%v\n", g["key"], g["status"], g["count"], g["migrations"])
		}
		return w.Flush()
	case "kpis":
		var ks []map[string]any
		if err := a.do("GET", "/api/kpis?fleet="+url.QueryEscape(f["fleet"]), nil, &ks); err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 2, 2, 2, ' ', 0)
		fmt.Fprintln(w, "RUN\tASSESSED\tCLASSES (e/m/h)\tHIT RATE\tPROMPTS\tPROMPTS/MIG\tTRANSLATED\tTESTED\tTOKENS\tSEARCHES\tPOOR MATCH\tREQ +/-")
		for _, k := range ks {
			cm, _ := k["class_mix"].(map[string]any)
			fmt.Fprintf(w, "%v\t%v\t%v/%v/%v\t%.0f%%\t%v\t%.1f\t%v\t%v\t%v\t%v\t%.0f%%\t+%v/-%v\n", k["run"], k["migrations"], num(cm["easy"]), num(cm["medium"]), num(cm["hard"]),
				num(k["avg_rule_hit_rate"])*100, k["human_prompts"], num(k["prompts_per_migration"]), k["translated"], k["tested"], k["llm_tokens"], k["context_searches"], num(k["poor_match_rate"])*100, k["context_requests_opened"], k["context_requests_resolved"])
		}
		return w.Flush()
	case "label":
		if len(pos) < 1 {
			return fmt.Errorf("label NAME (e.g. first-database)")
		}
		if err := a.do("POST", "/api/label", map[string]any{"label": pos[0]}, &raw); err != nil {
			return err
		}
		result(raw)
	case "init":
		if err := a.do("POST", "/api/"+cmd, map[string]any{}, &raw); err != nil {
			return err
		}
		result(raw)
	case "reset":
		if f["yes"] != "true" {
			return fmt.Errorf("reset deletes every memory the factory wrote in its datapacks and its whole queue; rerun with --yes")
		}
		if err := a.do("POST", "/api/reset", map[string]any{}, &raw); err != nil {
			return err
		}
		result(raw)
	case "wait":
		// Until the factory settles: nothing running, statuses unchanged for three polls.
		timeout := 900 * time.Second
		if f["timeout"] != "" {
			if d, err := time.ParseDuration(f["timeout"] + "s"); err == nil {
				timeout = d
			}
		}
		deadline := time.Now().Add(timeout)
		last, same := "", 0
		for time.Now().Before(deadline) {
			var st struct {
				Orch struct {
					Active map[string]string `json:"active"`
				} `json:"orchestrator"`
				Statuses map[string]int `json:"statuses"`
				Tasks    int            `json:"open_tasks"`
				Reviews  int            `json:"open_reviews"`
			}
			if err := a.do("GET", "/api/status?x=1"+pq, nil, &st); err != nil {
				return err
			}
			b, _ := json.Marshal(st.Statuses)
			busy := len(st.Orch.Active) > 0
			for k, n := range st.Statuses {
				if n > 0 && (k == "SUBMITTED" || strings.HasSuffix(k, "ING") && k != "WAITING") {
					busy = true
				}
			}
			if !busy && string(b) == last {
				same++
			} else {
				same = 0
			}
			last = string(b)
			if same >= 3 {
				fmt.Printf("settled: %s · open agent tasks %d · open reviews %d\n", last, st.Tasks, st.Reviews)
				return nil
			}
			time.Sleep(2 * time.Second)
		}
		return fmt.Errorf("the factory didn't settle in %s", timeout)
	case "status-json":
		if err := a.do("GET", "/api/status", nil, &raw); err != nil {
			return err
		}
		fmt.Println(string(raw))
	default:
		cmds := []string{"project", "board", "wait", "submit", "show", "log", "tasks", "review", "rules", "rule", "promote", "release", "retry", "cancel", "connection", "delete-cluster", "policy", "gaps", "kpis", "label", "init", "reset"}
		sort.Strings(cmds)
		return fmt.Errorf("unknown command %q (try: %s)", cmd, strings.Join(cmds, ", "))
	}
	return nil
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}
