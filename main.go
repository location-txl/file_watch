package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
)

func main() {
	var (
		debounce       = flag.Duration("debounce", 200*time.Millisecond, "去抖/合并窗口（例如 200ms、1s）")
		recursive      = flag.Bool("recursive", true, "递归监听子目录")
		followSymlinks = flag.Bool("follow-symlinks", true, "递归遍历时跟随符号链接目录（自动做循环检测）")
		showVersion    = flag.Bool("version", false, "打印版本并退出")
	)

	flag.Usage = func() {
		_, _ = fmt.Fprintln(os.Stderr, "用法：dir_watch [选项] <目录> [目录...]")
		_, _ = fmt.Fprintln(os.Stderr, "")
		_, _ = fmt.Fprintln(os.Stderr, "输出：JSON Lines（每行一个 JSON 事件对象）到 stdout；错误信息写 stderr。")
		_, _ = fmt.Fprintln(os.Stderr, "")
		_, _ = fmt.Fprintln(os.Stderr, "选项：")
		flag.PrintDefaults()
	}

	flag.Parse()
	if *showVersion {
		fmt.Println(versionString())
		return
	}

	if *debounce <= 0 {
		exitErr(errors.New("-debounce 必须 > 0"))
	}
	roots, err := parseRoots(flag.Args())
	if err != nil {
		exitErr(err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	w, err := fsnotify.NewWatcher()
	if err != nil {
		exitErr(err)
	}
	defer func() { _ = w.Close() }()

	state := &watchState{
		watcher:        w,
		recursive:      *recursive,
		followSymlinks: *followSymlinks,
		watchedReal:    map[string]string{},
		watchedAlias:   map[string]struct{}{},
	}

	for _, root := range roots {
		if err := state.watchTree(root); err != nil {
			exitErr(err)
		}
	}

	agg := newAggregator(*debounce, roots)
	flushTicker := time.NewTicker(*debounce)
	defer flushTicker.Stop()

	enc := json.NewEncoder(os.Stdout)

	for {
		select {
		case <-ctx.Done():
			agg.flushTo(enc)
			return
		case err := <-w.Errors:
			if err != nil {
				_, _ = fmt.Fprintln(os.Stderr, "watch error:", err)
			}
		case ev, ok := <-w.Events:
			if !ok {
				agg.flushTo(enc)
				return
			}
			state.handleEvent(ev)
			agg.record(ev)
		case <-flushTicker.C:
			agg.flushTo(enc)
		}
	}
}

func versionString() string {
	return "dir_watch v0.1.0"
}

func exitErr(err error) {
	_, _ = fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}

func parseRoots(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, errors.New("缺少目录参数")
	}

	roots := make([]string, 0, len(args))
	for _, raw := range args {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, fmt.Errorf("解析路径失败 %q: %w", raw, err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("无法访问目录 %q: %w", abs, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("不是目录: %q", abs)
		}
		roots = append(roots, filepath.Clean(abs))
	}

	if len(roots) == 0 {
		return nil, errors.New("缺少目录参数")
	}

	sort.Slice(roots, func(i, j int) bool { return len(roots[i]) > len(roots[j]) })
	return roots, nil
}

type watchState struct {
	watcher        *fsnotify.Watcher
	recursive      bool
	followSymlinks bool

	mu           sync.Mutex
	watchedReal  map[string]string      // real dir -> alias dir (first seen)
	watchedAlias map[string]struct{}    // alias dir
}

func (s *watchState) handleEvent(ev fsnotify.Event) {
	if !s.recursive {
		return
	}
	if ev.Op&fsnotify.Create == 0 {
		return
	}

	path := filepath.Clean(ev.Name)
	go s.tryWatchNewDir(path)
}

func (s *watchState) tryWatchNewDir(path string) {
	for i := 0; i < 6; i++ {
		info, err := os.Stat(path)
		if err == nil {
			if !info.IsDir() {
				return
			}
			_ = s.watchTree(path)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *watchState) watchTree(root string) error {
	root = filepath.Clean(root)
	if !s.recursive {
		return s.watchDir(root)
	}

	return walkDirs(root, s.followSymlinks, func(dir string, real string) error {
		return s.watchDirWithReal(dir, real)
	})
}

func (s *watchState) watchDir(dir string) error {
	real, err := realDir(dir)
	if err != nil {
		real = dir
	}
	return s.watchDirWithReal(dir, real)
}

func (s *watchState) watchDirWithReal(alias string, real string) error {
	alias = filepath.Clean(alias)
	real = filepath.Clean(real)

	s.mu.Lock()
	aliasKey := canonicalPath(alias)
	realKey := canonicalPath(real)

	if _, ok := s.watchedAlias[aliasKey]; ok {
		s.mu.Unlock()
		return nil
	}
	if _, ok := s.watchedReal[realKey]; ok {
		s.mu.Unlock()
		return nil
	}

	info, err := os.Stat(alias)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if !info.IsDir() {
		s.mu.Unlock()
		return nil
	}

	if err := s.watcher.Add(alias); err != nil {
		s.mu.Unlock()
		return err
	}

	s.watchedAlias[aliasKey] = struct{}{}
	s.watchedReal[realKey] = alias
	s.mu.Unlock()

	return nil
}

func realDir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func walkDirs(root string, followSymlinks bool, visit func(dir string, real string) error) error {
	stack := []string{root}
	seenReal := map[string]struct{}{}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		real, err := realDir(dir)
		if err != nil {
			real = dir
		}

		realKey := canonicalPath(real)
		if _, ok := seenReal[realKey]; ok {
			continue
		}
		seenReal[realKey] = struct{}{}

		if err := visit(dir, real); err != nil {
			return err
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				continue
			}
			continue
		}

		for _, ent := range entries {
			child := filepath.Join(dir, ent.Name())

			if ent.IsDir() {
				stack = append(stack, child)
				continue
			}

			if !followSymlinks {
				continue
			}

			if ent.Type()&os.ModeSymlink == 0 {
				continue
			}

			info, err := os.Stat(child)
			if err != nil {
				continue
			}
			if info.IsDir() {
				stack = append(stack, child)
			}
		}
	}

	return nil
}

type opType int

const (
	opUnknown opType = iota
	opChmod
	opWrite
	opCreate
	opRename
	opRemove
)

func (o opType) String() string {
	switch o {
	case opCreate:
		return "create"
	case opWrite:
		return "write"
	case opRemove:
		return "remove"
	case opRename:
		return "rename"
	case opChmod:
		return "chmod"
	default:
		return "unknown"
	}
}

func opFromFsnotify(op fsnotify.Op) opType {
	switch {
	case op&fsnotify.Remove != 0:
		return opRemove
	case op&fsnotify.Rename != 0:
		return opRename
	case op&fsnotify.Create != 0:
		return opCreate
	case op&fsnotify.Write != 0:
		return opWrite
	case op&fsnotify.Chmod != 0:
		return opChmod
	default:
		return opUnknown
	}
}

func opPrecedence(a, b opType) opType {
	if a >= b {
		return a
	}
	return b
}

type outputEvent struct {
	V     int    `json:"v"`
	TS    string `json:"ts"`
	Op    string `json:"op"`
	Path  string `json:"path"`
	Root  string `json:"root,omitempty"`
	IsDir *bool  `json:"is_dir,omitempty"`
}

type aggEntry struct {
	op    opType
	ts    time.Time
	root  string
	isDir *bool
}

type aggregator struct {
	roots []string
	mu    sync.Mutex
	buf   map[string]*aggEntry
}

func newAggregator(_ time.Duration, roots []string) *aggregator {
	return &aggregator{
		roots: append([]string(nil), roots...),
		buf:   map[string]*aggEntry{},
	}
}

func (a *aggregator) record(ev fsnotify.Event) {
	path := filepath.Clean(ev.Name)
	op := opFromFsnotify(ev.Op)
	if op == opUnknown {
		return
	}

	root := a.findRoot(path)

	var isDir *bool
	if op == opCreate || op == opWrite || op == opChmod {
		if info, err := os.Stat(path); err == nil {
			v := info.IsDir()
			isDir = &v
		}
	}

	now := time.Now()

	a.mu.Lock()
	defer a.mu.Unlock()

	entry := a.buf[path]
	if entry == nil {
		a.buf[path] = &aggEntry{op: op, ts: now, root: root, isDir: isDir}
		return
	}

	entry.op = opPrecedence(entry.op, op)
	entry.ts = now
	if entry.root == "" {
		entry.root = root
	}
	if entry.isDir == nil {
		entry.isDir = isDir
	}
}

func (a *aggregator) flushTo(enc *json.Encoder) {
	a.mu.Lock()
	if len(a.buf) == 0 {
		a.mu.Unlock()
		return
	}

	events := make([]outputEvent, 0, len(a.buf))
	for path, entry := range a.buf {
		events = append(events, outputEvent{
			V:     1,
			TS:    entry.ts.UTC().Format(time.RFC3339Nano),
			Op:    entry.op.String(),
			Path:  path,
			Root:  entry.root,
			IsDir: entry.isDir,
		})
		delete(a.buf, path)
	}
	a.mu.Unlock()

	sort.Slice(events, func(i, j int) bool {
		if events[i].TS != events[j].TS {
			return events[i].TS < events[j].TS
		}
		return events[i].Path < events[j].Path
	})

	for _, e := range events {
		if err := enc.Encode(e); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, "encode error:", err)
		}
	}
}

func (a *aggregator) findRoot(path string) string {
	for _, root := range a.roots {
		if hasPathPrefix(path, root) {
			return root
		}
	}
	return ""
}

func hasPathPrefix(path, prefix string) bool {
	path = filepath.Clean(path)
	prefix = filepath.Clean(prefix)

	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
		prefix = strings.ToLower(prefix)
	}

	if path == prefix {
		return true
	}
	sep := string(os.PathSeparator)
	if !strings.HasSuffix(prefix, sep) {
		prefix += sep
	}
	return strings.HasPrefix(path, prefix)
}

func canonicalPath(path string) string {
	path = filepath.Clean(path)
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return path
}
