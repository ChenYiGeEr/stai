package applyfixes

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// Options is one apply-fixes invocation. TTY must be true only when the
// real stdin is a terminal. A non-terminal reader, including a pipe, does
// not write. Tests that simulate a terminal set TTY and pass scripted keys.
// auto_apply is not an input: a config key of that name changes nothing here.
type Options struct {
	Repo   string
	DryRun bool
	TTY    bool
	In     io.Reader
	Out    io.Writer
}

type item struct {
	entry   Entry
	parsed  parsedPatch
	notDiff bool
}

// Run reads the manifest and asks before each write. Exit 0 means there was
// at least one entry the user could accept, and skip or quit kept every
// entry they did not accept. Exit 1 means the repo was not a place to start
// (no manifest, no adoptable patch, not a terminal) or every entry was
// rejected before a prompt. Nothing is written on exit 1.
func Run(ctx context.Context, opt Options) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if opt.Out == nil {
		opt.Out = io.Discard
	}
	root, err := repoRoot(opt.Repo)
	if err != nil {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_not_repo", opt.Repo))
		return 1
	}
	if !opt.TTY {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_no_tty"))
		return 1
	}
	gdir, err := absoluteGitDir(root)
	if err != nil {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_not_repo", opt.Repo))
		return 1
	}
	m, err := loadManifest(manifestPath(gdir))
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_manifest_missing", ".git/"+ManifestName))
			return 1
		}
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_manifest_bad", err.Error()))
		return 1
	}
	if err := m.validate(); err != nil {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_manifest_bad", err.Error()))
		return 1
	}
	items := classify(m.Entries)
	adoptable := 0
	for _, it := range items {
		if !it.notDiff {
			adoptable++
		}
	}
	if adoptable == 0 {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_none"))
		return 1
	}
	if opt.DryRun {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_dry_banner"))
	}
	if m.Source == SourceReviewBranch {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_source_branch"))
	} else {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_source"))
	}
	files := reviewFileSet(m.Files)
	stage := m.Source == SourceReview
	prompted := false
	accepted := 0
	for i, it := range items {
		fmt.Fprintln(opt.Out, i18n.T("apply_fixes_entry", i+1, len(items), it.label()))
		if it.notDiff {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_skip_not_diff"))
			continue
		}
		if it.parsed.badKind != "" {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_skip_outside", it.parsed.badPath))
			continue
		}
		if outside := firstOutside(root, it.parsed.paths); outside != "" {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_skip_outside", outside))
			continue
		}
		if missing := firstNotInDiff(files, it.parsed.paths); missing != "" {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_skip_not_in_diff", missing))
			continue
		}
		if err := gitApplyCheck(ctx, root, it.entry.Patch); err != nil {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_skip_check", err.Error()))
			continue
		}
		if ctx.Err() != nil {
			return finish(opt.Out, prompted, accepted)
		}
		prompted = true
		writePreview(opt.Out, it.entry.Patch)
	keyLoop:
		for {
			fmt.Fprintln(opt.Out, i18n.T("apply_fixes_prompt"))
			key, err := nextKey(ctx, opt.In)
			if err != nil {
				fmt.Fprintln(opt.Out, i18n.T("apply_fixes_quit"))
				return finish(opt.Out, true, accepted)
			}
			switch key {
			case 'a':
				if opt.DryRun {
					fmt.Fprintln(opt.Out, i18n.T("apply_fixes_dry_kept"))
					break keyLoop
				}
				label := strings.Join(it.parsed.paths, ", ")
				if err := applyEntry(ctx, root, gdir, it.entry.Patch, it.parsed.paths, stage, nil); err != nil {
					fmt.Fprintln(opt.Out, i18n.T("apply_fixes_apply_failed", err.Error()))
					break keyLoop
				}
				accepted++
				if stage {
					fmt.Fprintln(opt.Out, i18n.T("apply_fixes_accepted_staged", label))
				} else {
					fmt.Fprintln(opt.Out, i18n.T("apply_fixes_accepted", label))
				}
				break keyLoop
			case 's':
				fmt.Fprintln(opt.Out, i18n.T("apply_fixes_skipped"))
				break keyLoop
			case 'p':
				writePreview(opt.Out, it.entry.Patch)
			case 'q':
				fmt.Fprintln(opt.Out, i18n.T("apply_fixes_quit"))
				return finish(opt.Out, true, accepted)
			default:
				fmt.Fprintln(opt.Out, i18n.T("apply_fixes_unknown_key", string(key)))
			}
		}
	}
	return finish(opt.Out, prompted, accepted)
}

func finish(w io.Writer, prompted bool, accepted int) int {
	if !prompted {
		return 1
	}
	if accepted > 0 {
		fmt.Fprintln(w, i18n.T("apply_fixes_hint"))
	}
	return 0
}

func classify(entries []Entry) []item {
	items := make([]item, 0, len(entries))
	for _, e := range entries {
		p, err := parseUnified(e.Patch)
		if err != nil {
			items = append(items, item{entry: e, notDiff: true})
			continue
		}
		items = append(items, item{entry: e, parsed: p})
	}
	return items
}

func (it item) label() string {
	if it.parsed.badPath != "" {
		return it.parsed.badPath
	}
	if it.entry.Location != "" {
		return it.entry.Location
	}
	if len(it.parsed.paths) > 0 {
		return strings.Join(it.parsed.paths, ", ")
	}
	return "-"
}

func firstOutside(root string, paths []string) string {
	for _, p := range paths {
		if !pathInsideWorktree(root, p) {
			return p
		}
	}
	return ""
}

func firstNotInDiff(files map[string]struct{}, paths []string) string {
	for _, p := range paths {
		if _, ok := files[p]; !ok {
			return p
		}
	}
	return ""
}

func writePreview(w io.Writer, patch string) {
	fmt.Fprintln(w, i18n.T("apply_fixes_preview"))
	if !strings.HasSuffix(patch, "\n") {
		patch += "\n"
	}
	io.WriteString(w, patch)
}

func manifestPath(gitDir string) string {
	return strings.TrimRight(gitDir, "/") + "/" + ManifestName
}

func nextKey(ctx context.Context, r io.Reader) (byte, error) {
	if r == nil {
		return 0, io.EOF
	}
	for {
		b, err := readByte(ctx, r)
		if err != nil {
			return 0, err
		}
		switch b {
		case ' ', '\t', '\n', '\r':
			continue
		default:
			return b, nil
		}
	}
}

func readByte(ctx context.Context, r io.Reader) (byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	type result struct {
		b   byte
		n   int
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var buf [1]byte
		n, err := r.Read(buf[:])
		ch <- result{b: buf[0], n: n, err: err}
	}()
	select {
	case <-ctx.Done():
		return 0, ctx.Err()
	case res := <-ch:
		if res.n == 1 {
			return res.b, nil
		}
		if res.err == nil {
			res.err = io.EOF
		}
		return 0, res.err
	}
}
