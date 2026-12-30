package main

import (
	"html/template"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/lrstanley/girc"
)

type observeStatus struct {
	Nick      string
	State     string
	Connected bool
	Mirror    bool
	Channels  []string
	Ignored   []string
	Today     int
	PMs       int
	Replied   int
	Last      string
	Records   []triggerRecord
}

var observePage = template.Must(template.New("observe").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Moloko</title>
<style>
body { font-family: sans-serif; margin: 1.5rem; background: #111; color: #eee; }
a { color: #9cf; }
.meta { color: #bbb; }
.card { border: 1px solid #333; padding: 0.8rem 1rem; margin: 0.8rem 0; }
.pm { color: #fc6; }
.channel { color: #9cf; }
pre { white-space: pre-wrap; word-break: break-word; }
</style>
</head>
<body>
<h1>Moloko</h1>
<p class="meta">{{.Nick}} is {{.State}}. IRC {{if .Connected}}connected{{else}}disconnected{{end}}. Mirror {{if .Mirror}}on{{else}}off{{end}}.</p>
<p>Channels: {{range .Channels}}{{.}} {{else}}none{{end}}</p>
<p>Ignore: {{range .Ignored}}{{.}} {{else}}none{{end}}</p>
<p>Today: {{.Today}} journal lines, {{.PMs}} PMs, {{.Replied}} replies. Last trigger: {{if .Last}}{{.Last}}{{else}}none{{end}}</p>
<h2>Triggers</h2>
{{range .Records}}
<div class="card">
<p><span class="{{.Kind}}">{{.Kind}}</span> {{.Time}} {{.Nick}} {{.Place}} {{.Outcome}}</p>
<pre>{{.Trigger}}</pre>
{{if .Response}}<pre>{{.Response}}</pre>{{end}}
</div>
{{else}}
<p>No trigger journal yet.</p>
{{end}}
</body>
</html>
`))

func observeHandler(holder *atomicConfig, vault *Vault, client *girc.Client) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)

			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "read only", http.StatusMethodNotAllowed)

			return
		}
		status := observeSnapshot(holder, vault, client)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			return
		}
		if err := observePage.Execute(w, status); err != nil {
			errorf("%v", err)
		}
	})

	return mux
}

func liveNick(client *girc.Client, fallback string) string {
	if client == nil {
		return fallback
	}
	if nick := strings.TrimSpace(client.GetNick()); nick != "" {
		return nick
	}

	return fallback
}

func observeSnapshot(holder *atomicConfig, vault *Vault, client *girc.Client) observeStatus {
	status := observeStatus{State: "awake"}
	if holder != nil {
		if cfg := holder.Load(); cfg != nil {
			status.Nick = liveNick(client, cfg.IrcNick)
			if cfg.Asleep {
				status.State = "asleep"
			}
			status.Mirror = cfg.Mirror
			status.Channels = channelNames(cfg)
			status.Ignored = append([]string(nil), cfg.Ignored...)
		}
	} else {
		status.Nick = liveNick(client, "")
	}
	if client != nil {
		status.Connected = client.IsConnected()
	}
	root := ""
	if vault != nil {
		root = vault.Root()
	}
	status.Records = readJournal(root, 0)
	status.Today, status.PMs, status.Replied, status.Last = journalCounts(status.Records)

	return status
}

func startObserve(holder *atomicConfig, vault *Vault, client *girc.Client) {
	listen := "127.0.0.1:8741"
	if holder != nil {
		if cfg := holder.Load(); cfg != nil && strings.TrimSpace(cfg.ObserveListen) != "" {
			listen = strings.TrimSpace(cfg.ObserveListen)
		}
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		errorf("observe listen %q: %v", listen, err)

		return
	}
	if host != "127.0.0.1" && host != "::1" && host != "localhost" {
		errorf("observe listen %q is not localhost", listen)

		return
	}
	server := &http.Server{
		Addr:              listen,
		Handler:           observeHandler(holder, vault, client),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		infof("observe listen %s", listen)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errorf("observe: %v", err)
		}
	}()
}
