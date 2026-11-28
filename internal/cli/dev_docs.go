package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/m0r4a/kubecracked/internal/theme"
)

// devDocsCmd checks every docs link of the catalog: the page answers 200, it
// isn't a redirect stub (docs.cilium.io answers moved pages with a JavaScript
// redirect and a 200), and the #anchor exists on it. It doesn't touch the
// cluster: `kc dev test` checks the explain paths.
func devDocsCmd(app **App) *cobra.Command {
	var parallel int
	cmd := &cobra.Command{
		Use:   "docs [id...]",
		Short: "Check the docs links of every challenge (or of the given ones)",
		RunE: func(_ *cobra.Command, args []string) error {
			a := *app
			targets := a.Catalog.Challenges
			if len(args) > 0 {
				targets = nil
				for _, id := range args {
					ch, err := a.Challenge(id)
					if err != nil {
						return err
					}
					targets = append(targets, ch)
				}
			}
			// One request per page, however many challenges and anchors use it.
			users := map[string][]string{}
			for _, ch := range targets {
				for _, d := range ch.Docs {
					users[d.URL] = append(users[d.URL], ch.ID)
				}
			}
			pages := map[string]bool{}
			for u := range users {
				page, _, _ := strings.Cut(u, "#")
				pages[page] = true
			}

			ctx, cancel := signalCtx(0)
			defer cancel()
			var mu sync.Mutex
			bodies := map[string]string{}
			errs := map[string]error{}
			sem := make(chan struct{}, max(parallel, 1))
			var wg sync.WaitGroup
			for page := range pages {
				wg.Add(1)
				sem <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-sem }()
					body, err := fetchDoc(ctx, page)
					mu.Lock()
					defer mu.Unlock()
					bodies[page], errs[page] = body, err
				}()
			}
			wg.Wait()

			var bad int
			for _, u := range slices.Sorted(maps.Keys(users)) {
				page, anchor, _ := strings.Cut(u, "#")
				err := errs[page]
				if err == nil && anchor != "" && !hasAnchor(bodies[page], anchor) {
					err = fmt.Errorf("no #%s on the page", anchor)
				}
				if err == nil {
					continue
				}
				bad++
				lipgloss.Printf("%s %s %s\n    %s\n", theme.Bad.Render(theme.IconFail), u, theme.Dim.Render(strings.Join(users[u], " ")), err)
			}
			if bad > 0 {
				return fmt.Errorf("%d of %d links are broken", bad, len(users))
			}
			lipgloss.Printf("%s %d links OK\n", theme.Ok.Render(theme.IconPass), len(users))
			return nil
		},
	}
	cmd.Flags().IntVarP(&parallel, "parallel", "p", 8, "pages fetched concurrently")
	return cmd
}

// noRedirects reports a redirect instead of following it: an old path that
// redirects still works today, but the link should point at the new page.
var noRedirects = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// redirectStubs are texts of pages that answer 200 but only redirect elsewhere.
var redirectStubs = []string{`http-equiv="refresh"`, "You should have been redirected"}

// fetchDoc returns the body of url, or why it isn't a usable page. It tries
// twice, since a docs site can drop one request out of hundreds.
func fetchDoc(ctx context.Context, url string) (string, error) {
	var err error
	for range 2 {
		var body string
		body, err = fetchOnce(ctx, url)
		if err == nil {
			for _, s := range redirectStubs {
				if strings.Contains(body, s) {
					return "", fmt.Errorf("the page is a redirect stub (%s)", s)
				}
			}
			return body, nil
		}
	}
	return "", err
}

func fetchOnce(ctx context.Context, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := noRedirects.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if loc := resp.Header.Get("Location"); resp.StatusCode/100 == 3 && loc != "" {
		return "", fmt.Errorf("HTTP %d, redirects to %s", resp.StatusCode, loc)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

// hasAnchor reports whether body has an element with id anchor. kubernetes.io
// writes ids unquoted (id=name), other sites quote them.
func hasAnchor(body, anchor string) bool {
	re := regexp.MustCompile(`id=["']?` + regexp.QuoteMeta(anchor) + `["'\s>]`)
	return re.MatchString(body)
}
