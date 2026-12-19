package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/directionless/gh-prdash/pkg/derive"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

//go:embed templates static
var assets embed.FS

// csp forbids inline script and style, so only /static/ code runs.
const csp = "default-src 'self'; style-src 'self'; script-src 'self'"

// The template funcs only format values; they hold no logic beyond mapping an
// enum to its sort key, CSS class or label.
type statusCell struct{ Class, Icon, Label string }

// cell renders a status as a pill; labels name what pass and fail mean for
// the column. StatusNone has no label, so the page shows a dash.
func cell(s derive.Status, pass, fail string) statusCell {
	switch s {
	case derive.StatusPass:
		return statusCell{"g", "✓", pass}
	case derive.StatusFail:
		return statusCell{"r", "✗", fail}
	case derive.StatusPending:
		return statusCell{"y", "●", "pending"}
	case derive.StatusNone:
		return statusCell{}
	default:
		return statusCell{}
	}
}

var funcs = template.FuncMap{
	"lower":   strings.ToLower,
	"claCell": func(s derive.Status) statusCell { return cell(s, "signed", "missing") },
	"ciCell":  func(s derive.Status) statusCell { return cell(s, "passing", "failing") },
	"age": func(days int) string {
		if days <= 0 {
			return "today"
		}
		return fmt.Sprintf("%dd", days)
	},
	// ageKey sorts by when the PR was opened, newest first, so PRs opened
	// the same day still sort by age instead of tying on whole days.
	"ageKey": func(t time.Time) int64 { return -t.Unix() },
	// statusKey sorts a check that never reported with the failures: an
	// EasyCLA that posted no status, or CI whose workflows never ran, needs
	// the same attention as a red one.
	"statusKey": func(s derive.Status) int {
		switch s {
		case derive.StatusFail, derive.StatusNone:
			return 0
		case derive.StatusPending:
			return 1
		case derive.StatusPass:
			return 2
		default:
			return 0
		}
	},
	"youKey": func(s derive.ReviewState) int {
		switch s {
		case derive.StateChanges:
			return 0
		case derive.StateDismissed:
			return 1
		case derive.StateCommented:
			return 2
		case derive.StateApproved:
			return 3
		case derive.StateNone:
			return -1
		default:
			return -1
		}
	},
	"stateClass": func(s derive.ReviewState) string {
		switch s {
		case derive.StateApproved:
			return "g"
		case derive.StateChanges:
			return "r"
		case derive.StateCommented, derive.StateDismissed, derive.StateNone:
			return "n"
		default:
			return "n"
		}
	},
	"stateLabel": func(s derive.ReviewState) string {
		switch s {
		case derive.StateChanges:
			return "changes"
		case derive.StateNone:
			return ""
		case derive.StateApproved, derive.StateCommented, derive.StateDismissed:
			return string(s)
		default:
			return string(s)
		}
	},
	// copilotKey sorts a verdict on an older commit with no verdict at all:
	// either way Copilot needs asking again.
	"copilotKey": func(c derive.CopilotReview) int {
		if c.Stale {
			return 5
		}
		switch c.Verdict {
		case derive.VerdictRed:
			return 0
		case derive.VerdictYellow:
			return 1
		case derive.VerdictBlue:
			return 2
		case derive.VerdictUnknown:
			return 3
		case derive.VerdictGreen:
			return 4
		case derive.VerdictNone, derive.VerdictFailed:
			return 5
		default:
			return 5
		}
	},
	"verdictClass": func(v derive.Verdict) string {
		switch v {
		case derive.VerdictGreen:
			return "g"
		case derive.VerdictYellow:
			return "y"
		case derive.VerdictRed:
			return "r"
		case derive.VerdictBlue:
			return "b"
		case derive.VerdictNone, derive.VerdictFailed, derive.VerdictUnknown:
			return "n"
		default:
			return "n"
		}
	},
	"verdictLabel": func(v derive.Verdict) string {
		if v == derive.VerdictBlue {
			return "closer look"
		}
		return v.String()
	},
	"llmKey": derive.LLMSortKey,
	"llmClass": func(v reviews.Verdict) string {
		switch v {
		case reviews.Green:
			return "g"
		case reviews.Yellow:
			return "y"
		case reviews.Red:
			return "r"
		case reviews.Unknown:
			return "n"
		default:
			return "n"
		}
	},
	// laneClass matches each lane's pill to its swimlane heading colour.
	"laneClass": func(l derive.Lane) string {
		switch l {
		case derive.LaneReady, derive.LaneApproved:
			return "g"
		case derive.LanePushed:
			return "b"
		case derive.LaneWaiting:
			return "y"
		case derive.LaneNew, derive.LaneMine:
			return "n"
		default:
			return "n"
		}
	},
	"pushes": func(n int) string {
		switch {
		case n == 1:
			return "1 commit since"
		case n > 1:
			return fmt.Sprintf("%d commits since", n)
		default:
			return "updated since"
		}
	},
}

var pageTmpl = template.Must(template.New("page.html.tmpl").Funcs(funcs).ParseFS(assets, "templates/page.html.tmpl"))

type laneView struct {
	Lane  derive.Lane
	Rows  []rowView
	Table tableView
}

type rowView struct {
	derive.Row
	Idx int // position in Snapshot.Rows, so the page can restore it
}

type tableView struct {
	Rows   []rowView
	HasCLA bool
	HasLLM bool
	// HasLane shows each row's lane; only the flat view has it, as in the
	// swimlanes every row of a section shares one.
	HasLane bool
	View    string // "l" (lanes) or "f" (flat): keeps detail row ids unique, as each row can show in both
	Cols    int    // column count, for the detail rows' full-width cell
}

// baseCols counts the columns every table has: PR, author, age, CI, you,
// others and copilot.
const baseCols = 7

func newTable(view string, rows []rowView, snap Snapshot) tableView {
	t := tableView{Rows: rows, HasCLA: snap.HasCLA, HasLLM: snap.HasLLM, HasLane: view == "f", View: view, Cols: baseCols}
	if t.HasLane {
		t.Cols++
	}
	if t.HasCLA {
		t.Cols++
	}
	if t.HasLLM {
		t.Cols++
	}
	return t
}

type pageView struct {
	Snapshot
	Loaded    bool
	Refreshed string
	Lanes     []laneView
	Flat      tableView
}

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%d d ago", int(d/(24*time.Hour)))
	}
}

func buildView(snap Snapshot, now time.Time) pageView {
	v := pageView{Snapshot: snap, Loaded: !snap.FetchedAt.IsZero()}
	if v.Loaded {
		v.Refreshed = ago(now.Sub(snap.FetchedAt))
	}
	byLane := map[derive.Lane][]rowView{}
	var flat []rowView
	for i, r := range snap.Rows {
		rv := rowView{Row: r, Idx: i}
		byLane[r.Lane] = append(byLane[r.Lane], rv)
		if r.Lane != derive.LaneMine {
			flat = append(flat, rv)
		}
	}
	v.Flat = newTable("f", flat, snap)
	for _, l := range derive.LaneOrder {
		if rows := byLane[l]; len(rows) > 0 {
			v.Lanes = append(v.Lanes, laneView{Lane: l, Rows: rows, Table: newTable("l", rows, snap)})
		}
	}
	return v
}

// Handler serves the dashboard page, static files, refresh and health.
func Handler(s *Store, logger *slog.Logger) http.Handler {
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := pageTmpl.Execute(&buf, buildView(s.Snapshot(), time.Now())); err != nil {
			logger.Error("render page", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", csp)
		if _, err := w.Write(buf.Bytes()); err != nil {
			logger.Debug("write page", "err", err)
		}
	})
	mux.HandleFunc("POST /refresh", func(w http.ResponseWriter, r *http.Request) {
		s.RefreshNow()
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.Write([]byte("ok\n")); err != nil {
			logger.Debug("write healthz", "err", err)
		}
	})
	return mux
}
