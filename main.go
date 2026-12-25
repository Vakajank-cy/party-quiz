// Party Quiz: a quiz server for one room. The TV shows /tv, phones join at /.
package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	mrand "math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"rsc.io/qr"
)

//go:embed tv.html phone.html art.js fonts.css questions.json
var files embed.FS

// Question holds every text in three languages: lt, ru, en.
type Question struct {
	Cat  string
	Text [3]string
	Opts [3][]string // the correct one is always first in the file
}

type Player struct {
	ID, Name   string
	Color      int
	Score      int
	Gain       int
	Streak     int
	Answer     int // -1 = none
	AnsweredAt time.Time
	Seen       time.Time
}

const revealTime = 7 * time.Second

type Game struct {
	sync.Mutex
	phase    string // lobby, question, reveal, final
	players  []*Player
	qs       []Question
	order    []int // answer position -> option index of the current question
	n        int
	start    time.Time
	end      time.Time
	seconds  int
	all      []Question
	used     map[string]bool // asked since the program started, so rounds do not repeat
	joinURL  string
	shuffler *mrand.Rand
}

func loadQuestions() ([]Question, error) {
	raw, err := files.ReadFile("questions.json")
	if err != nil {
		return nil, err
	}
	var rows [][3]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	var out []Question
	for i, r := range rows {
		var q Question
		if err := json.Unmarshal(r[0], &q.Cat); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(r[1], &q.Text); err != nil {
			return nil, err
		}
		var same []string
		if json.Unmarshal(r[2], &same) == nil {
			q.Opts = [3][]string{same, same, same}
		} else if err := json.Unmarshal(r[2], &q.Opts); err != nil {
			return nil, err
		}
		for _, o := range q.Opts {
			if len(o) != 4 {
				return nil, fmt.Errorf("question %d needs 4 answers", i)
			}
		}
		out = append(out, q)
	}
	return out, nil
}

func (g *Game) find(id string) *Player {
	for _, p := range g.players {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// hostID is the first player still connected; that phone can start and skip.
func (g *Game) hostID() string {
	for _, p := range g.players {
		if time.Since(p.Seen) < 8*time.Second {
			return p.ID
		}
	}
	return ""
}

func (g *Game) begin(cats []string, count, seconds int) bool {
	want := map[string]bool{}
	for _, c := range cats {
		want[c] = true
	}
	var pool []Question
	for _, q := range g.all {
		if len(want) == 0 || want[q.Cat] {
			pool = append(pool, q)
		}
	}
	if len(pool) == 0 || len(g.players) == 0 {
		return false
	}
	if count < 1 {
		count = 10
	}
	if count > len(pool) {
		count = len(pool)
	}
	var fresh, seen []Question
	for _, i := range g.shuffler.Perm(len(pool)) {
		if g.used[pool[i].Text[2]] {
			seen = append(seen, pool[i])
		} else {
			fresh = append(fresh, pool[i])
		}
	}
	g.qs = append(fresh, seen...)[:count]
	if seconds < 5 || seconds > 60 {
		seconds = 20
	}
	g.seconds = seconds
	for _, p := range g.players {
		p.Score, p.Streak, p.Gain = 0, 0, 0
	}
	g.n = -1
	g.next()
	return true
}

func (g *Game) next() {
	g.n++
	if g.n >= len(g.qs) {
		g.phase = "final"
		return
	}
	g.used[g.qs[g.n].Text[2]] = true
	g.order = g.shuffler.Perm(4)
	for _, p := range g.players {
		p.Answer, p.Gain = -1, 0
	}
	g.phase = "question"
	g.start = time.Now()
	g.end = g.start.Add(time.Duration(g.seconds) * time.Second)
}

func (g *Game) reveal() {
	total := float64(g.seconds)
	for _, p := range g.players {
		if p.Answer >= 0 && g.order[p.Answer] == 0 {
			took := p.AnsweredAt.Sub(g.start).Seconds()
			p.Streak++
			p.Gain = 500 + int(500*(1-took/total))
			if p.Streak > 1 {
				bonus := (p.Streak - 1) * 50
				if bonus > 200 {
					bonus = 200
				}
				p.Gain += bonus
			}
			p.Score += p.Gain
		} else {
			p.Streak, p.Gain = 0, 0
		}
	}
	g.phase = "reveal"
	g.end = time.Now().Add(revealTime)
}

func (g *Game) tick() {
	g.Lock()
	defer g.Unlock()
	now := time.Now()
	switch g.phase {
	case "question":
		// Players whose phone has gone quiet must not hold up the room.
		active, done := 0, 0
		for _, p := range g.players {
			if p.Answer >= 0 {
				active++
				done++
			} else if now.Sub(p.Seen) < 8*time.Second {
				active++
			}
		}
		if now.After(g.end) || (active > 0 && active == done) {
			g.reveal()
		}
	case "reveal":
		if now.After(g.end) {
			g.next()
		}
	}
}

type playerView struct {
	Name   string `json:"name"`
	Color  int    `json:"color"`
	Score  int    `json:"score"`
	Gain   int    `json:"gain"`
	Streak int    `json:"streak"`
	Done   bool   `json:"done"`
	Online bool   `json:"online"`
	Me     bool   `json:"me"`
	Key    string `json:"key"`
}

func (g *Game) state(id string) map[string]any {
	me := g.find(id)
	if me != nil {
		me.Seen = time.Now()
	}
	views := []playerView{}
	for _, p := range g.players {
		views = append(views, playerView{p.Name, p.Color, p.Score, p.Gain, p.Streak, p.Answer >= 0,
			time.Since(p.Seen) < 8*time.Second, p == me, p.ID[:6]})
	}
	if g.phase != "lobby" {
		sort.SliceStable(views, func(a, b int) bool { return views[a].Score > views[b].Score })
	}
	counts := map[string]int{}
	for _, q := range g.all {
		counts[q.Cat]++
	}
	s := map[string]any{"phase": g.phase, "players": views, "url": g.joinURL, "cats": counts,
		"n": g.n, "total": len(g.qs), "joined": me != nil, "host": me != nil && g.hostID() == me.ID}
	if g.phase == "question" || g.phase == "reveal" {
		q := g.qs[g.n]
		var opts [3][4]string
		correct := 0
		for pos, oi := range g.order {
			for l := range opts {
				opts[l][pos] = q.Opts[l][oi]
			}
			if oi == 0 {
				correct = pos
			}
		}
		s["cat"], s["text"], s["opts"] = q.Cat, q.Text, opts
		s["left"] = time.Until(g.end).Milliseconds()
		s["seconds"] = g.seconds
		if me != nil {
			s["answer"] = me.Answer
		}
		if g.phase == "reveal" { // the right answer never leaves the server earlier
			var tally [4]int
			for _, p := range g.players {
				if p.Answer >= 0 {
					tally[p.Answer]++
				}
			}
			s["correct"], s["tally"] = correct, tally
		}
	}
	return s
}

func lanIP() string {
	// No packet is sent: this only asks the system which address it would use.
	if c, err := net.Dial("udp", "192.0.2.1:9"); err == nil {
		defer c.Close()
		if ip := c.LocalAddr().(*net.UDPAddr).IP; !ip.IsLoopback() {
			return ip.String()
		}
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			return n.IP.String()
		}
	}
	return "127.0.0.1"
}

func qrSVG(text string) string {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="-3 -3 %d %d" shape-rendering="crispEdges"><path fill="#fff" d="M-3-3h%dv%dh-%dz"/><path fill="#1d1235" d="`,
		code.Size+6, code.Size+6, code.Size+6, code.Size+6, code.Size+6)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x, y)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}

func openBrowser(url string) {
	switch runtime.GOOS {
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		_ = exec.Command("open", url).Start()
	default:
		_ = exec.Command("xdg-open", url).Start()
	}
}

func cleanName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 14 {
		r = r[:14]
	}
	return strings.TrimSpace(string(r))
}

func (g *Game) routes() http.Handler {
	mux := http.NewServeMux()
	page := func(path, file, kind string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			b, _ := files.ReadFile(file)
			w.Header().Set("Content-Type", kind)
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(b)
		})
	}
	page("/", "phone.html", "text/html; charset=utf-8")
	page("/tv", "tv.html", "text/html; charset=utf-8")
	page("/art.js", "art.js", "text/javascript; charset=utf-8")
	page("/fonts.css", "fonts.css", "text/css; charset=utf-8")
	mux.HandleFunc("/qr.svg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/svg+xml")
		fmt.Fprint(w, qrSVG(g.joinURL))
	})

	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		g.Lock()
		s := g.state(r.Header.Get("X-Player"))
		g.Unlock()
		reply(w, s)
	})

	type msg struct {
		Name    string   `json:"name"`
		Answer  int      `json:"answer"`
		N       int      `json:"n"`
		Cats    []string `json:"cats"`
		Count   int      `json:"count"`
		Seconds int      `json:"seconds"`
		Key     string   `json:"key"`
	}
	post := func(path string, f func(id string, tv bool, m msg) (any, int)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			// JSON only: another website cannot send this without a preflight.
			if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			var m msg
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&m); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			g.Lock()
			v, code := f(r.Header.Get("X-Player"), r.Header.Get("X-Screen") == "tv", m)
			g.Unlock()
			if code != 0 {
				http.Error(w, fmt.Sprint(v), code)
				return
			}
			reply(w, v)
		})
	}
	ok := map[string]bool{"ok": true}

	post("/api/join", func(id string, _ bool, m msg) (any, int) {
		name := cleanName(m.Name)
		if name == "" {
			return "name", http.StatusBadRequest
		}
		for _, p := range g.players {
			if p.ID != id && strings.EqualFold(p.Name, name) {
				return "taken", http.StatusConflict
			}
		}
		if p := g.find(id); p != nil {
			p.Name = name
			return map[string]string{"id": p.ID}, 0
		}
		if len(g.players) >= 40 {
			return "full", http.StatusConflict
		}
		b := make([]byte, 16)
		_, _ = rand.Read(b)
		p := &Player{ID: hex.EncodeToString(b), Name: name, Color: g.freeColor(), Answer: -1, Seen: time.Now()}
		g.players = append(g.players, p)
		return map[string]string{"id": p.ID}, 0
	})
	post("/api/answer", func(id string, _ bool, m msg) (any, int) {
		p := g.find(id)
		if p == nil || g.phase != "question" || m.N != g.n || p.Answer >= 0 || m.Answer < 0 || m.Answer > 3 || time.Now().After(g.end) {
			return "no", http.StatusConflict
		}
		p.Answer, p.AnsweredAt = m.Answer, time.Now()
		return ok, 0
	})
	control := func(path string, f func(m msg) bool) {
		post(path, func(id string, tv bool, m msg) (any, int) {
			if !tv && (id == "" || id != g.hostID()) {
				return "host only", http.StatusForbidden
			}
			if !f(m) {
				return "no", http.StatusConflict
			}
			return ok, 0
		})
	}
	control("/api/start", func(m msg) bool {
		return (g.phase == "lobby" || g.phase == "final") && g.begin(m.Cats, m.Count, m.Seconds)
	})
	control("/api/next", func(m msg) bool {
		if m.N != g.n { // a double press must not skip a question
			return false
		}
		switch g.phase {
		case "question":
			g.reveal()
		case "reveal":
			g.next()
		default:
			return false
		}
		return true
	})
	control("/api/lobby", func(msg) bool {
		g.phase = "lobby"
		return true
	})
	control("/api/kick", func(m msg) bool {
		for i, p := range g.players {
			if p.ID[:6] == m.Key {
				g.players = append(g.players[:i], g.players[i+1:]...)
				return true
			}
		}
		return false
	})
	return mux
}

func (g *Game) freeColor() int {
	taken := map[int]int{}
	for _, p := range g.players {
		taken[p.Color]++
	}
	best := 0
	for c := 1; c < 10; c++ {
		if taken[c] < taken[best] {
			best = c
		}
	}
	return best
}

func main() {
	qs, err := loadQuestions()
	if err != nil {
		log.Fatal(err)
	}
	var ln net.Listener
	port := 8090
	for ; port < 8110; port++ {
		if ln, err = net.Listen("tcp", fmt.Sprintf(":%d", port)); err == nil {
			break
		}
	}
	if err != nil {
		log.Fatal("No free port: ", err)
	}
	g := &Game{phase: "lobby", all: qs, used: map[string]bool{}, joinURL: fmt.Sprintf("http://%s:%d", lanIP(), port),
		shuffler: mrand.New(mrand.NewSource(time.Now().UnixNano()))}
	go func() {
		for range time.Tick(200 * time.Millisecond) {
			g.tick()
		}
	}()
	tv := fmt.Sprintf("http://localhost:%d/tv", port)
	fmt.Printf("\n  PARTY QUIZ\n\n  TV / ekranas / экран:       %s/tv\n  Phones / telefonai / телефоны: %s\n\n  Keep this window open. Neuždaryk šio lango. Не закрывайте это окно.\n\n", g.joinURL, g.joinURL)
	if os.Getenv("NO_BROWSER") == "" {
		openBrowser(tv)
	}
	srv := &http.Server{Handler: g.routes(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.Serve(ln))
}
