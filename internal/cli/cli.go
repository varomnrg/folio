// Package cli is the folio command-line client: a thin wrapper over the /api/v1 HTTP API.
package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"
)

// Run executes one client command and returns the process exit code.
func Run(args []string, version string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	c := &client{in: stdin, out: stdout, err: stderr, getenv: getenv, version: version, http: &http.Client{Timeout: 2 * time.Minute}}
	if err := c.run(args); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "folio:", err)
		}
		return 1
	}
	return 0
}

type client struct {
	in      io.Reader
	out     io.Writer
	err     io.Writer
	getenv  func(string) string
	version string
	http    *http.Client
	json    bool
}

const usage = `usage: folio [serve | <command>]

commands:
  publish FILE|-  [--slug s] [--title t] [--public] [--password p] [--expires 7d] [--description d] [--markdown]
  update SLUG [FILE|-] [--title t] [--public=bool] [--password p] [--expires 7d] [--description d] [--markdown]
  list [QUERY] [--starred]
  get SLUG [--html] [--version n]
  stats SLUG
  delete SLUG [--yes]
  share SLUG EMAIL
  unshare SLUG EMAIL
  shares SLUG
  data SLUG [--clear]
  login [URL]
  version

Every command accepts --json. .md and .markdown files are published as Markdown (--markdown for
stdin). Credentials: FOLIO_URL and FOLIO_TOKEN, or "folio login".`

func (c *client) run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		fmt.Fprintln(c.out, usage)
		return nil
	case "version":
		fmt.Fprintln(c.out, c.version)
		return nil
	case "login":
		return c.login(rest)
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(c.err)
	fs.BoolVar(&c.json, "json", false, "print JSON")
	var f struct {
		slug, title, password, expires, description string
		public                                      string
		html, yes, markdown, clear, starred         bool
		version                                     int
	}
	switch cmd {
	case "publish", "update":
		fs.StringVar(&f.title, "title", "", "title (default: the file's <title>)")
		fs.StringVar(&f.password, "password", "", "password viewers must enter (update: empty removes it)")
		fs.StringVar(&f.expires, "expires", "", "lifetime, e.g. 7d (update: 0 removes it)")
		fs.StringVar(&f.description, "description", "", "short description for link previews")
		fs.BoolVar(&f.markdown, "markdown", false, "the input is Markdown (automatic for .md files)")
		if cmd == "publish" {
			fs.StringVar(&f.slug, "slug", "", "readable slug")
			fs.BoolFunc("public", "make it public", func(s string) error { f.public = "true"; return nil })
		} else {
			fs.Var(boolString{&f.public}, "public", "--public or --public=false")
		}
	case "get":
		fs.BoolVar(&f.html, "html", false, "print only the HTML")
		fs.IntVar(&f.version, "version", 0, "version number")
	case "delete":
		fs.BoolVar(&f.yes, "yes", false, "do not ask")
	case "data":
		fs.BoolVar(&f.clear, "clear", false, "delete all saved data")
	case "list":
		fs.BoolVar(&f.starred, "starred", false, "only starred artifacts")
	case "share", "unshare", "shares", "stats":
	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, usage)
	}
	if err := fs.Parse(reorder(rest, fs)); err != nil {
		return err
	}
	pos := fs.Args()
	set := map[string]bool{}
	fs.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
	base, token, err := c.credentials()
	if err != nil {
		return err
	}
	api := func(method, path string, body any, out any) error {
		return c.call(base, token, method, path, body, out)
	}

	switch cmd {
	case "publish":
		if len(pos) != 1 {
			return errors.New("usage: folio publish FILE|- [flags]")
		}
		html, err := c.readInput(pos[0])
		if err != nil {
			return err
		}
		body := map[string]any{}
		if f.markdown || isMarkdown(pos[0]) {
			body["markdown"] = html // title defaults to the first # heading on the server
			if f.title != "" {
				body["title"] = f.title
			}
		} else {
			title := f.title
			if title == "" {
				if title = htmlTitle(html); title == "" {
					return errors.New("no title: pass --title or give the page a <title>")
				}
			}
			body["title"], body["html"] = title, html
		}
		if f.slug != "" {
			body["slug"] = f.slug
		}
		if f.public == "true" {
			body["public"] = true
		}
		if f.password != "" {
			body["password"] = f.password
		}
		if f.description != "" {
			body["description"] = f.description
		}
		if f.expires != "" {
			if body["expires_in_days"], err = days(f.expires); err != nil {
				return err
			}
		}
		var info map[string]any
		if err := api("POST", "/api/v1/artifacts", body, &info); err != nil {
			return err
		}
		return c.show(info, func() string { return link(info) })
	case "update":
		if len(pos) < 1 || len(pos) > 2 {
			return errors.New("usage: folio update SLUG [FILE|-] [flags]")
		}
		body := map[string]any{}
		if len(pos) == 2 {
			field := "html"
			if f.markdown || isMarkdown(pos[1]) {
				field = "markdown"
			}
			if body[field], err = c.readInput(pos[1]); err != nil {
				return err
			}
		}
		if set["title"] {
			body["title"] = f.title
		}
		if set["password"] {
			body["password"] = f.password
		}
		if set["description"] {
			body["description"] = f.description
		}
		if set["expires"] {
			if body["expires_in_days"], err = days(f.expires); err != nil {
				return err
			}
		}
		if set["public"] {
			b, err := strconv.ParseBool(f.public)
			if err != nil {
				return errors.New("--public must be true or false")
			}
			body["public"] = b
		}
		if len(body) == 0 {
			return errors.New("nothing to update")
		}
		var info map[string]any
		if err := api("PATCH", "/api/v1/artifacts/"+url.PathEscape(pos[0]), body, &info); err != nil {
			return err
		}
		return c.show(info, func() string { return link(info) })
	case "list":
		q := ""
		if len(pos) > 0 {
			q = strings.Join(pos, " ")
		}
		var out struct {
			Artifacts []map[string]any `json:"artifacts"`
		}
		path := "/api/v1/artifacts?q=" + url.QueryEscape(q)
		if f.starred {
			path += "&starred=1"
		}
		if err := api("GET", path, nil, &out); err != nil {
			return err
		}
		return c.show(out, func() string {
			var b strings.Builder
			for _, a := range out.Artifacts {
				vis := "private"
				if a["public"] == true {
					vis = "public"
				}
				star := ""
				if a["starred"] == true {
					star = "\t★"
				}
				fmt.Fprintf(&b, "%s\t%s\tv%v\t%s%s\n", a["slug"], vis, a["version"], a["title"], star)
			}
			return strings.TrimRight(b.String(), "\n")
		})
	case "get":
		if len(pos) != 1 {
			return errors.New("usage: folio get SLUG [--html]")
		}
		path := "/api/v1/artifacts/" + url.PathEscape(pos[0])
		if f.version > 0 {
			path += "?version=" + strconv.Itoa(f.version)
		}
		var out map[string]any
		if err := api("GET", path, nil, &out); err != nil {
			return err
		}
		if f.html && !c.json {
			fmt.Fprint(c.out, out["html"])
			return nil
		}
		if !c.json {
			delete(out, "html")
		}
		return c.show(out, func() string { return describe(out) })
	case "stats":
		if len(pos) != 1 {
			return errors.New("usage: folio stats SLUG")
		}
		var out struct {
			Days []struct {
				Day      string `json:"day"`
				Views    int    `json:"views"`
				Visitors int    `json:"visitors"`
				Phone    int    `json:"phone"`
				Desktop  int    `json:"desktop"`
			} `json:"days"`
			Referrers []struct {
				Domain string `json:"domain"`
				Views  int    `json:"views"`
			} `json:"referrers"`
		}
		var raw map[string]any
		if err := api("GET", "/api/v1/artifacts/"+url.PathEscape(pos[0])+"/stats", nil, &raw); err != nil {
			return err
		}
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &out)
		return c.show(raw, func() string {
			var sb strings.Builder
			fmt.Fprintf(&sb, "7 days: %v views, %v visitors\n30 days: %v views, %v visitors\n", raw["views_7d"], raw["visitors_7d"], raw["views_30d"], raw["visitors_30d"])
			for _, d := range out.Days {
				if d.Views > 0 {
					fmt.Fprintf(&sb, "%s\t%d views\t%d visitors\n", d.Day, d.Views, d.Visitors)
				}
			}
			for _, r := range out.Referrers {
				fmt.Fprintf(&sb, "from %s\t%d\n", r.Domain, r.Views)
			}
			return strings.TrimRight(sb.String(), "\n")
		})
	case "delete":
		if len(pos) != 1 {
			return errors.New("usage: folio delete SLUG [--yes]")
		}
		if !f.yes {
			fmt.Fprintf(c.err, "Delete %s and all its versions? [y/N] ", pos[0])
			line, _ := bufio.NewReader(c.in).ReadString('\n')
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				return errors.New("not deleted")
			}
		}
		var out map[string]any
		if err := api("DELETE", "/api/v1/artifacts/"+url.PathEscape(pos[0]), nil, &out); err != nil {
			return err
		}
		return c.show(out, func() string { return "deleted " + pos[0] })
	case "share", "unshare":
		if len(pos) != 2 {
			return fmt.Errorf("usage: folio %s SLUG EMAIL", cmd)
		}
		var out map[string]any
		path := "/api/v1/artifacts/" + url.PathEscape(pos[0]) + "/shares"
		var err error
		if cmd == "share" {
			err = api("POST", path, map[string]string{"email": pos[1]}, &out)
		} else {
			err = api("DELETE", path+"/"+url.PathEscape(pos[1]), nil, &out)
		}
		if err != nil {
			return err
		}
		return c.show(out, func() string { return cmd + "d " + pos[0] + " with " + pos[1] })
	case "data":
		if len(pos) != 1 {
			return errors.New("usage: folio data SLUG [--clear]")
		}
		path := "/api/v1/artifacts/" + url.PathEscape(pos[0]) + "/data"
		if f.clear {
			var out map[string]any
			if err := api("DELETE", path, nil, &out); err != nil {
				return err
			}
			return c.show(out, func() string { return "cleared saved data of " + pos[0] })
		}
		var out struct {
			Entries []struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			} `json:"entries"`
		}
		if err := api("GET", path, nil, &out); err != nil {
			return err
		}
		return c.show(out, func() string {
			var b strings.Builder
			for _, e := range out.Entries {
				fmt.Fprintf(&b, "%s\t%s\n", e.Key, e.Value)
			}
			return strings.TrimRight(b.String(), "\n")
		})
	case "shares":
		if len(pos) != 1 {
			return errors.New("usage: folio shares SLUG")
		}
		var out struct {
			Recipients []map[string]any `json:"recipients"`
		}
		if err := api("GET", "/api/v1/artifacts/"+url.PathEscape(pos[0])+"/shares", nil, &out); err != nil {
			return err
		}
		return c.show(out, func() string {
			var b strings.Builder
			for _, r := range out.Recipients {
				opened := "not opened"
				if r["opened"] == true {
					opened = "opened"
				}
				fmt.Fprintf(&b, "%s\t%s\n", r["email"], opened)
			}
			return strings.TrimRight(b.String(), "\n")
		})
	}
	return nil
}

// boolString is a flag usable bare (--public) or with a value (--public=false); it keeps the text.
type boolString struct{ p *string }

func (b boolString) String() string {
	if b.p == nil {
		return ""
	}
	return *b.p
}
func (b boolString) Set(s string) error { *b.p = s; return nil }
func (b boolString) IsBoolFlag() bool   { return true }

// reorder moves flags ahead of positional arguments so `folio publish page.html --public` works.
func reorder(args []string, fs *flag.FlagSet) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-" || !strings.HasPrefix(a, "-") {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if strings.Contains(name, "=") {
			continue
		}
		if fl := fs.Lookup(name); fl != nil {
			if bf, ok := fl.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
				continue
			}
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		}
	}
	return append(flags, pos...)
}

func (c *client) show(v any, text func() string) error {
	if c.json {
		enc := json.NewEncoder(c.out)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	if s := text(); s != "" {
		fmt.Fprintln(c.out, s)
	}
	return nil
}

func link(info map[string]any) string {
	if u, _ := info["public_url"].(string); u != "" {
		return u
	}
	u, _ := info["url"].(string)
	return u
}

func describe(m map[string]any) string {
	var b strings.Builder
	for _, k := range []string{"slug", "title", "version", "shown_version", "public", "has_password", "expires_at", "description", "size_bytes", "updated_at", "url", "public_url"} {
		if v, ok := m[k]; ok {
			fmt.Fprintf(&b, "%s: %v\n", k, v)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

var titleRE = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

func htmlTitle(html string) string {
	if m := titleRE.FindStringSubmatch(html); m != nil {
		return strings.Join(strings.Fields(m[1]), " ")
	}
	return ""
}

func days(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(s), "d"))
	if err != nil || n < 0 {
		return 0, errors.New("--expires is a number of days, like 7d")
	}
	return n, nil
}

func isMarkdown(name string) bool {
	n := strings.ToLower(name)
	return strings.HasSuffix(n, ".md") || strings.HasSuffix(n, ".markdown")
}

func (c *client) readInput(name string) (string, error) {
	var b []byte
	var err error
	if name == "-" {
		b, err = io.ReadAll(c.in)
	} else {
		b, err = os.ReadFile(name)
	}
	return string(b), err
}

// credentials reads FOLIO_URL/FOLIO_TOKEN, falling back to the login config file.
func (c *client) credentials() (string, string, error) {
	base, token := c.getenv("FOLIO_URL"), c.getenv("FOLIO_TOKEN")
	if base == "" || token == "" {
		fb, ft := readConfig(c.configPath())
		if base == "" {
			base = fb
		}
		if token == "" {
			token = ft
		}
	}
	if base == "" || token == "" {
		return "", "", errors.New("not logged in: run `folio login`, or set FOLIO_URL and FOLIO_TOKEN")
	}
	return strings.TrimRight(base, "/"), token, nil
}

func (c *client) configPath() string {
	if p := c.getenv("FOLIO_CONFIG"); p != "" {
		return p
	}
	dir := c.getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home := c.getenv("HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "folio", "config")
}

func readConfig(path string) (base, token string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "url":
			base = strings.TrimSpace(v)
		case "token":
			token = strings.TrimSpace(v)
		}
	}
	return
}

// login asks for the folio URL and token (the token is read without echo) and saves them 0600.
func (c *client) login(args []string) error {
	fs := flag.NewFlagSet("login", flag.ContinueOnError)
	fs.SetOutput(c.err)
	base := fs.String("url", c.getenv("FOLIO_URL"), "folio URL")
	if err := fs.Parse(reorder(args, fs)); err != nil {
		return err
	}
	if fs.NArg() > 0 { // folio login https://folio.example
		*base = fs.Arg(0)
	}
	r := bufio.NewReader(c.in)
	if *base == "" {
		fmt.Fprint(c.err, "Folio URL: ")
		line, _ := r.ReadString('\n')
		*base = strings.TrimSpace(line)
	}
	if !strings.HasPrefix(*base, "http://") && !strings.HasPrefix(*base, "https://") {
		return errors.New("the URL must start with http:// or https://")
	}
	var token string
	if f, ok := c.in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(c.err, "Token (not shown): ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(c.err)
		if err != nil {
			return err
		}
		token = string(b)
	} else {
		line, _ := r.ReadString('\n')
		token = line
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return errors.New("no token given")
	}
	// Verify before saving.
	if err := c.call(strings.TrimRight(*base, "/"), token, "GET", "/api/v1/artifacts?q=", nil, nil); err != nil {
		return err
	}
	path := c.configPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte("url="+strings.TrimRight(*base, "/")+"\ntoken="+token+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	fmt.Fprintln(c.out, "logged in; saved to", path)
	return nil
}

func (c *client) call(base, token, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", "folio-cli/"+c.version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if res.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s (HTTP %d)", e.Error, res.StatusCode)
		}
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
