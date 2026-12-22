package main

// Browser-approved login (OSF-3): `osf login --url …` without --token starts
// a device-authorization request, shows a link and code, and polls until a
// signed-in member approves it in the browser (internal/api/login.go).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

type loginStart struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	Path       string `json:"verification_path"`
	Interval   int    `json:"interval"`
	ExpiresIn  int    `json:"expires_in"`
}

type loginResult struct {
	Token   string `json:"token"`
	Project struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	} `json:"project"`
}

// siteURL: the factory API base is https://<domain>/api/factory; the
// approval page lives on the same origin.
func siteURL(apiBase string) string {
	base := strings.TrimRight(apiBase, "/")
	base, _ = strings.CutSuffix(base, "/api/factory")
	return base
}

// deviceLogin runs the whole flow and returns the approved token. say
// prints for the person; open tries to open the browser (nil = don't).
// repo (owner/name, "" = none) lets the approval page preselect its project.
func deviceLogin(ctx context.Context, apiBase, repo string, say io.Writer, open func(string) error) (loginResult, error) {
	c := newClient(config{URL: apiBase}) // no token yet: these two routes take none
	info := clientInfo("")
	if repo != "" {
		info["repo"] = repo
	}
	var st loginStart
	if err := c.do(ctx, "/agent/login", map[string]any{"client": info}, &st); err != nil {
		return loginResult{}, err
	}
	link := siteURL(apiBase) + st.Path
	fmt.Fprintf(say, "Open this page, check the code and approve:\n\n  %s\n\n  code: %s\n\nWaiting for approval (expires in %d min)…\n", link, st.UserCode, max(st.ExpiresIn/60, 1))
	if open != nil {
		if err := open(link); err != nil {
			fmt.Fprintln(say, "(couldn't open a browser; open the link yourself)")
		}
	}
	every := time.Duration(max(st.Interval, 1)) * time.Second
	for {
		select {
		case <-ctx.Done():
			return loginResult{}, ctx.Err()
		case <-time.After(every):
		}
		var res loginResult
		err := c.do(ctx, "/agent/login/poll", map[string]any{"device_code": st.DeviceCode}, &res)
		switch {
		case err == nil:
			return res, nil
		case isStatus(err, 428): // authorization_pending
		case isStatus(err, 429): // slow_down
			every += 5 * time.Second
		case isStatus(err, 403):
			return loginResult{}, errors.New("login denied in the browser")
		case isStatus(err, 410):
			return loginResult{}, errors.New("login expired: run `osf login` again")
		default:
			return loginResult{}, err
		}
	}
}

// openBrowser: best effort, no dependency.
func openBrowser(link string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", link)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", link)
	default:
		cmd = exec.Command("xdg-open", link)
	}
	return cmd.Start()
}
