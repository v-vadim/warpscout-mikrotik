package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type settings struct {
	args                    []string
	confIndex               int
	equals                  bool
	filename, output, state string
	interval                time.Duration
	extraCount              int
	mode, binary            string
}

// Split arguments with quotes and escapes, without executing shell syntax.
func splitArgs(s string) ([]string, error) {
	var args []string
	var b strings.Builder
	var quote rune
	escaped, started := false, false
	for _, c := range s {
		if escaped {
			b.WriteRune(c)
			escaped = false
			started = true
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			started = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				b.WriteRune(c)
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			started = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			if started {
				args = append(args, b.String())
				b.Reset()
				started = false
			}
			continue
		}
		b.WriteRune(c)
		started = true
	}
	if escaped || quote != 0 {
		return nil, fmt.Errorf("unclosed quote or escape in SCAN_COMMAND")
	}
	if started {
		args = append(args, b.String())
	}
	return args, nil
}

func readSettings() (settings, error) {
	s := settings{output: "/output", state: "/state", mode: strings.TrimSpace(os.Getenv("RUN_MODE"))}
	if s.mode == "" {
		s.mode = "auto"
	}
	if s.mode != "auto" && s.mode != "manual" {
		return s, fmt.Errorf("RUN_MODE must be auto or manual")
	}
	if s.mode == "manual" {
		return s, nil
	}
	command := strings.TrimSpace(os.Getenv("SCAN_COMMAND"))
	if command == "" {
		return s, fmt.Errorf("SCAN_COMMAND is required in Envs list warpscout")
	}
	args, err := splitArgs(command)
	if err != nil {
		return s, err
	}
	s.binary, args, err = selectScanner(args)
	if err != nil {
		return s, err
	}
	count := 0
	for i, a := range args {
		key, _, _ := strings.Cut(a, "=")
		switch key {
		case "-a", "--a", "-account", "--account":
			return s, fmt.Errorf("account location is fixed at /state; configure Mounts")
		case "-conf", "--conf":
			count++
			if strings.Contains(a, "=") {
				s.confIndex = i
				s.equals = true
				_, s.filename, _ = strings.Cut(a, "=")
			} else {
				if i+1 >= len(args) {
					return s, fmt.Errorf("-conf needs a filename")
				}
				s.confIndex = i + 1
				s.filename = args[i+1]
			}
		}
	}
	if count != 1 {
		return s, fmt.Errorf("exactly one -conf filename is required")
	}
	if s.filename == "" || s.filename == "." || s.filename == ".." || s.filename == "-" || strings.ContainsAny(s.filename, "/\\") {
		return s, fmt.Errorf("-conf must be a filename without a directory; mount dst=/output")
	}
	raw := strings.TrimSpace(os.Getenv("INTERVAL_SECONDS"))
	if raw == "" {
		return s, fmt.Errorf("INTERVAL_SECONDS is required in Envs list warpscout")
	}
	seconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || seconds < 0 || seconds > int64((1<<63-1)/time.Second) {
		return s, fmt.Errorf("invalid INTERVAL_SECONDS")
	}
	extra := strings.TrimSpace(os.Getenv("EXTRA_CONFIG_COUNT"))
	if extra != "" {
		s.extraCount, err = strconv.Atoi(extra)
		if err != nil || s.extraCount < 0 || s.extraCount > 1000 {
			return s, fmt.Errorf("EXTRA_CONFIG_COUNT must be between 0 and 1000")
		}
	}
	s.args = args
	s.interval = time.Duration(seconds) * time.Second
	return s, nil
}

func run(ctx context.Context, binary string, args []string, dir string) error {
	cmd := exec.CommandContext(ctx, "/usr/local/bin/"+binary, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 8 * time.Second
	return cmd.Run()
}

type executor func(context.Context, []string, string) error

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".marker-*.tmp")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func scanOnce(ctx context.Context, s settings, execute executor) error {
	if err := os.MkdirAll(s.output, 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(s.state, 0700); err != nil {
		return err
	}
	account := filepath.Join(s.state, "warpscout-account.json")
	if _, err := os.Stat(account); os.IsNotExist(err) {
		fmt.Println("Registering a persistent WARP account")
		if err = execute(ctx, []string{"register", "-account", account, "-plain"}, s.state); err != nil {
			return fmt.Errorf("registration failed: %w", err)
		}
	} else if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.output, ".warpscout-*.tmp")
	if err != nil {
		return err
	}
	temp := f.Name()
	f.Close()
	defer os.Remove(temp)
	args := append([]string(nil), s.args...)
	if s.equals {
		args[s.confIndex] = "-conf=" + temp
	} else {
		args[s.confIndex] = temp
	}
	args = append(args, "-account", account)
	plain, report := false, false
	for _, a := range s.args {
		key, _, _ := strings.Cut(a, "=")
		if key == "-plain" || key == "--plain" {
			plain = true
		}
		switch key {
		case "-o", "--o", "-output", "--output", "-no-report", "--no-report":
			report = true
		}
	}
	if !plain {
		args = append(args, "-plain")
	}
	if !report {
		args = append(args, "-no-report")
	}
	reportPath := ""
	if s.extraCount > 0 {
		var cleanup func()
		args, reportPath, cleanup, err = withExtraReport(args, s.state)
		if err != nil {
			return err
		}
		defer cleanup()
	}
	fmt.Println("Scanning; target file:", filepath.Join(s.output, s.filename))
	if err = execute(ctx, args, s.state); err != nil {
		return fmt.Errorf("scan failed; previous config and marker kept: %w", err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	info, err := os.Stat(temp)
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		return fmt.Errorf("empty config; previous config and marker kept")
	}
	var extras [][]byte
	if s.extraCount > 0 {
		primary, readErr := os.ReadFile(temp)
		if readErr != nil {
			return readErr
		}
		extras, err = additionalConfigs(primary, reportPath, s.extraCount)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Additional configs unavailable:", err)
			extras = nil
		}
		if len(extras) < s.extraCount {
			fmt.Printf("Only %d of %d additional unique IPs available\n", len(extras), s.extraCount)
		}
	}
	// Generate the token before publication; write it only after the config.
	token := make([]byte, 16)
	if _, err = rand.Read(token); err != nil {
		return err
	}
	marker := []byte(time.Now().UTC().Format(time.RFC3339Nano) + " " + hex.EncodeToString(token) + "\n")
	if err = os.Chmod(temp, 0600); err != nil {
		return err
	}
	if err = os.Rename(temp, filepath.Join(s.output, s.filename)); err != nil {
		return err
	}
	if err = publishExtras(s, extras); err != nil {
		return fmt.Errorf("main config published, extras publication failed: %w", err)
	}
	if err = atomicWrite(filepath.Join(s.state, "last-success"), marker); err != nil {
		return fmt.Errorf("config published, but marker could not be written: %w", err)
	}
	fmt.Println("Published config and success marker:", s.filename)
	return nil
}

func main() {
	// Configs and temporary files are created with owner-only permissions.
	s, err := readSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	if s.mode == "manual" {
		fmt.Println("Manual mode; use warpscout or warpscout-tg in container shell. State: /state; configs: /output")
		<-ctx.Done()
		return
	}
	fmt.Println("Auto mode; scanner:", s.binary)
	execute := func(ctx context.Context, args []string, dir string) error { return run(ctx, s.binary, args, dir) }
	for {
		err = scanOnce(ctx, s, execute)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		if s.interval == 0 {
			if err != nil {
				os.Exit(1)
			}
			return
		}
		fmt.Printf("Next scan in %d seconds\n", int64(s.interval/time.Second))
		timer := time.NewTimer(s.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Keep a user-requested report; otherwise request a private report for this run.
// This does not change scanning, filters, ranking or the main generated config.
func withExtraReport(args []string, state string) ([]string, string, func(), error) {
	out := make([]string, 0, len(args)+2)
	report := ""
	for i := 0; i < len(args); i++ {
		key, value, eq := strings.Cut(args[i], "=")
		switch key {
		case "-no-report", "--no-report":
			continue
		case "-o", "--o", "-output", "--output":
			if !eq {
				i++
				if i >= len(args) {
					return nil, "", nil, fmt.Errorf("report flag needs a filename")
				}
				value = args[i]
			}
			report = value
			continue
		}
		out = append(out, args[i])
	}
	cleanup := func() {}
	if report == "" {
		f, err := os.CreateTemp(state, ".extra-report-*.tmp")
		if err != nil {
			return nil, "", nil, err
		}
		report = f.Name()
		f.Close()
		cleanup = func() { os.Remove(report) }
	}
	if !filepath.IsAbs(report) {
		report = filepath.Join(state, report)
	}
	// Do not consume a previous run's report if warpscout cannot rewrite it.
	if err := os.WriteFile(report, nil, 0600); err != nil {
		cleanup()
		return nil, "", nil, err
	}
	out = append(out, "-o", report)
	return out, report, cleanup, nil
}

var endpointLine = regexp.MustCompile(`(?m)^([ \t]*Endpoint[ \t]*=[ \t]*)([^\r\n]+)`)

func additionalConfigs(primary []byte, report string, count int) ([][]byte, error) {
	matches := endpointLine.FindAllSubmatchIndex(primary, -1)
	if len(matches) != 1 {
		return nil, fmt.Errorf("extras require a single-peer native WG/AWG config")
	}
	m := matches[0]
	ep, err := netip.ParseAddrPort(strings.TrimSpace(string(primary[m[4]:m[5]])))
	if err != nil {
		return nil, fmt.Errorf("invalid primary endpoint: %w", err)
	}
	data, err := os.ReadFile(report)
	if err != nil {
		return nil, err
	}
	seen := map[netip.Addr]bool{ep.Addr().Unmap(): true}
	var extras [][]byte
	inRows := false
	foundHeader := false
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if inRows && strings.HasPrefix(fields[0], "#") {
			break
		}
		if !inRows {
			if fields[0] == "ENDPOINT" {
				inRows = true
				foundHeader = true
			}
			continue
		}
		candidate, parseErr := netip.ParseAddrPort(fields[0])
		if parseErr != nil {
			break
		}
		ip := candidate.Addr().Unmap()
		if seen[ip] {
			continue
		}
		seen[ip] = true
		conf := append([]byte(nil), primary[:m[4]]...)
		conf = append(conf, []byte(candidate.String())...)
		conf = append(conf, primary[m[5]:]...)
		extras = append(extras, conf)
		if len(extras) == count {
			break
		}
	}
	if !foundHeader {
		return nil, fmt.Errorf("report has no working endpoint table")
	}
	return extras, nil
}

func extraName(filename string, index int) string {
	ext := filepath.Ext(filename)
	return strings.TrimSuffix(filename, ext) + "-" + strconv.Itoa(index) + ext
}

// Track only files created by this wrapper, so reducing the count never leaves
// old endpoints loaded by mihomo and never removes unrelated user files.
func publishExtras(s settings, configs [][]byte) error {
	sum := sha256.Sum256([]byte(s.filename))
	manifest := filepath.Join(s.state, fmt.Sprintf(".extras-%x.json", sum[:8]))
	var old []string
	data, err := os.ReadFile(manifest)
	if err == nil {
		if err = json.Unmarshal(data, &old); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	current := make([]string, 0, len(configs))
	keep := map[string]bool{}
	for i, conf := range configs {
		name := extraName(s.filename, i+1)
		if err = atomicWrite(filepath.Join(s.output, name), conf); err != nil {
			return err
		}
		current = append(current, name)
		keep[name] = true
		fmt.Println("Published additional config:", name)
	}
	for _, name := range old {
		valid := false
		for i := 1; i <= 1000; i++ {
			if name == extraName(s.filename, i) {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("invalid extras manifest entry")
		}
		if !keep[name] {
			if err = os.Remove(filepath.Join(s.output, name)); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	data, err = json.Marshal(current)
	if err != nil {
		return err
	}
	return atomicWrite(manifest, data)
}

// An explicit executable always wins. Bare scan commands use the original unless
// they contain a Telegram-specific flag, even when that flag is explicitly false.
func selectScanner(args []string) (string, []string, error) {
	binary := ""
	if len(args) > 0 && (args[0] == "warpscout" || args[0] == "warpscout-tg") {
		binary = args[0]
		args = args[1:]
	}
	if len(args) == 0 || args[0] != "scan" {
		return "", nil, fmt.Errorf("SCAN_COMMAND must start with scan, warpscout scan or warpscout-tg scan")
	}
	if binary != "" {
		return binary, args, nil
	}
	binary = "warpscout"
	// Values are not flags, even when quoted values begin with a dash.
	valueFlags := strings.Fields("a account conf conf-type o output p proto t timeout jt tunnel-jobs n sample port sweep-ports ping-target tun-ping-count node country exclude-node exclude-country best-by mtu dns I interface target through inner-proto gen-i1 i1-sni jc jmin jmax i1 masque-sni masque-attempts padding rekey-after reject-after")
	takesValue := map[string]bool{}
	for _, name := range valueFlags {
		takesValue[name] = true
	}
	for i := 1; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") {
			continue
		}
		key, _, equals := strings.Cut(args[i], "=")
		key = strings.TrimLeft(key, "-")
		if key == "tg" || key == "tg-only" {
			binary = "warpscout-tg"
			break
		}
		if takesValue[key] && !equals {
			i++
		}
	}
	return binary, args, nil
}

