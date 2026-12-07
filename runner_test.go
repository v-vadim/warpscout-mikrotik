package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRequiredSettings(t *testing.T) {
	t.Setenv("SCAN_COMMAND", "")
	t.Setenv("INTERVAL_SECONDS", "21600")
	if _, e := readSettings(); e == nil {
		t.Fatal("missing command accepted")
	}
	t.Setenv("SCAN_COMMAND", "scan -p awg -tg-only -exclude-node DME -conf warp_ru_5.conf")
	t.Setenv("INTERVAL_SECONDS", "")
	if _, e := readSettings(); e == nil {
		t.Fatal("missing interval accepted")
	}
	t.Setenv("INTERVAL_SECONDS", "21600")
	s, e := readSettings()
	if e != nil || s.filename != "warp_ru_5.conf" {
		t.Fatal(s, e)
	}
	t.Setenv("SCAN_COMMAND", `scan -conf="warp name.conf"`)
	s, e = readSettings()
	if e != nil || !s.equals || s.filename != "warp name.conf" {
		t.Fatal(s, e)
	}
	for _, c := range []string{"scan -conf ../bad", "scan -conf a -conf b", "scan -conf a -account secret", "scan -conf -"} {
		t.Setenv("SCAN_COMMAND", c)
		if _, e := readSettings(); e == nil {
			t.Fatal("accepted", c)
		}
	}
}

func TestPublicationAndAccount(t *testing.T) {
	for _, mode := range []string{"success", "failure", "empty"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			state := filepath.Join(root, "state")
			os.Mkdir(state, 0700)
			account := filepath.Join(state, "warpscout-account.json")
			os.WriteFile(account, []byte("existing"), 0600)
			target := filepath.Join(root, "a.conf")
			os.WriteFile(target, []byte("old"), 0600)
			marker := filepath.Join(state, "last-success")
			os.WriteFile(marker, []byte("old-token"), 0600)
			s := settings{args: []string{"scan", "-conf", "a.conf"}, confIndex: 2, filename: "a.conf", output: root, state: state}
			registered := 0
			fake := func(ctx context.Context, args []string, dir string) error {
				if args[0] == "register" {
					registered++
					return os.WriteFile(account, []byte("new-account"), 0600)
				}
				if mode == "failure" {
					return fmt.Errorf("failed")
				}
				if mode == "empty" {
					return nil
				}
				return os.WriteFile(args[2], []byte("new-config"), 0600)
			}
			e := scanOnce(context.Background(), s, fake)
			data, _ := os.ReadFile(target)
			token, _ := os.ReadFile(marker)
			if registered != 0 {
				t.Fatal("existing account replaced")
			}
			if mode == "success" {
				if e != nil || string(data) != "new-config" || string(token) == "old-token" {
					t.Fatal(e, string(data), string(token))
				}
				oldToken := string(token)
				os.Remove(account)
				if e = scanOnce(context.Background(), s, fake); e != nil {
					t.Fatal(e)
				}
				token, _ = os.ReadFile(marker)
				if registered != 1 || string(token) == oldToken {
					t.Fatal("account/token not regenerated")
				}
			} else if e == nil || string(data) != "old" || string(token) != "old-token" {
				t.Fatal("failure changed publication", e)
			}
			entries, _ := os.ReadDir(root)
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".tmp") {
					t.Fatal("temp leaked")
				}
			}
		})
	}
}

func TestRegistrationFailure(t *testing.T) {
	root := t.TempDir()
	s := settings{output: root, state: root, filename: "a.conf", args: []string{"scan", "-conf", "a.conf"}, confIndex: 2}
	os.WriteFile(filepath.Join(root, "last-success"), []byte("old"), 0600)
	e := scanOnce(context.Background(), s, func(context.Context, []string, string) error { return fmt.Errorf("no network") })
	data, _ := os.ReadFile(filepath.Join(root, "last-success"))
	if e == nil || string(data) != "old" {
		t.Fatal(e)
	}
}

func TestExtraSettings(t *testing.T) {
	t.Setenv("SCAN_COMMAND", "scan -conf warp.conf")
	t.Setenv("INTERVAL_SECONDS", "0")
	for _, value := range []string{"", "0", "2"} {
		t.Setenv("EXTRA_CONFIG_COUNT", value)
		if _, err := readSettings(); err != nil {
			t.Fatal(err)
		}
	}
	for _, value := range []string{"-1", "two", "1001"} {
		t.Setenv("EXTRA_CONFIG_COUNT", value)
		if _, err := readSettings(); err == nil {
			t.Fatal(value)
		}
	}
}

func TestExtraRankingAndExactConfig(t *testing.T) {
	primary := []byte("[Interface]\r\nPrivateKey = secret\r\nI1 = <r 2><b 0x1234>\r\n[Peer]\r\nEndpoint = 188.114.98.1:2408\r\n")
	report := filepath.Join(t.TempDir(), "report.txt")
	os.WriteFile(report, []byte("# ranked by whatever the user requested\nENDPOINT ENDPOINT PING\n188.114.98.1:2408 1\n188.114.98.1:500 2\n188.114.98.3:500 3\n188.114.98.2:2408 4\n# torn down\n188.114.98.4:2408 5\nENDPOINT ENDPOINT PING\n188.114.98.5:2408 6\n"), 0600)
	extras, err := additionalConfigs(primary, report, 5)
	if err != nil || len(extras) != 2 {
		t.Fatal(err, len(extras))
	}
	for i, ep := range []string{"188.114.98.3:500", "188.114.98.2:2408"} {
		want := strings.Replace(string(primary), "188.114.98.1:2408", ep, 1)
		if string(extras[i]) != want {
			t.Fatal("config was changed beyond Endpoint")
		}
	}
}

func TestExtraIPv6AndInvalidReport(t *testing.T) {
	report := filepath.Join(t.TempDir(), "r")
	os.WriteFile(report, []byte("ENDPOINT PING\n[2606:4700::1]:2408 2\n[2606:4700::2]:500 3\n"), 0600)
	extras, err := additionalConfigs([]byte("[Peer]\nEndpoint = [2606:4700::1]:500\n"), report, 2)
	if err != nil || len(extras) != 1 || !strings.Contains(string(extras[0]), "[2606:4700::2]:500") {
		t.Fatal(err, extras)
	}
	os.WriteFile(report, []byte("unexpected format"), 0600)
	if _, err = additionalConfigs([]byte("Endpoint = 1.1.1.1:500\n"), report, 2); err == nil {
		t.Fatal("bad report accepted")
	}
}

func TestExtraScanPublication(t *testing.T) {
	for _, command := range []string{
		"scan -p awg -conf warp.conf",
		"scan -p awg -tg-only -P -tun-ping-count 20 -n 20 -jt 3 -t 3 -exclude-node DME -conf warp.conf",
		`scan -p awg -gen-i1 quic -jc 6 -jmin 10 -jmax 50 -no-report -conf=warp.conf`,
	} {
		t.Run(command, func(t *testing.T) {
			t.Setenv("SCAN_COMMAND", command)
			t.Setenv("INTERVAL_SECONDS", "0")
			t.Setenv("EXTRA_CONFIG_COUNT", "2")
			s, err := readSettings()
			if err != nil {
				t.Fatal(err)
			}
			s.output = t.TempDir()
			s.state = t.TempDir()
			os.WriteFile(filepath.Join(s.state, "warpscout-account.json"), []byte("keep"), 0600)
			primary := []byte("[Interface]\nPrivateKey = keep\nJc = 6\nI1 = <r 2>\n[Peer]\nEndpoint = 188.114.98.1:2408\n")
			calls := 0
			short := false
			execute := func(ctx context.Context, args []string, dir string) error {
				calls++
				conf, report := "", ""
				for i, a := range args {
					if a == "-no-report" {
						t.Fatal("report disabled")
					}
					if a == "-conf" {
						conf = args[i+1]
					}
					if strings.HasPrefix(a, "-conf=") {
						conf = strings.TrimPrefix(a, "-conf=")
					}
					if a == "-o" {
						report = args[i+1]
					}
				}
				if err := os.WriteFile(conf, primary, 0600); err != nil {
					return err
				}
				rows := "ENDPOINT PING\n188.114.98.1:2408 1\n188.114.98.2:500 2\n"
				if !short {
					rows += "188.114.98.3:2408 3\n"
				}
				return os.WriteFile(report, []byte(rows), 0600)
			}
			if err = scanOnce(context.Background(), s, execute); err != nil {
				t.Fatal(err)
			}
			actual, _ := os.ReadFile(filepath.Join(s.output, s.filename))
			if string(actual) != string(primary) || calls != 1 {
				t.Fatal("main changed or extra scan")
			}
			for _, name := range []string{"warp-1.conf", "warp-2.conf"} {
				if _, err = os.Stat(filepath.Join(s.output, name)); err != nil {
					t.Fatal(err)
				}
			}
			os.WriteFile(filepath.Join(s.output, "unrelated.conf"), []byte("keep"), 0600)
			short = true
			if err = scanOnce(context.Background(), s, execute); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(s.output, "warp-2.conf")); !os.IsNotExist(err) {
				t.Fatal("stale config kept")
			}
			s.extraCount = 0
			// Executor for old single-file behavior does not need a report.
			if err = scanOnce(context.Background(), s, func(_ context.Context, args []string, _ string) error {
				for i, a := range args {
					if a == "-conf" {
						return os.WriteFile(args[i+1], primary, 0600)
					}
					if strings.HasPrefix(a, "-conf=") {
						return os.WriteFile(strings.TrimPrefix(a, "-conf="), primary, 0600)
					}
				}
				return fmt.Errorf("no config")
			}); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(s.output, "warp-1.conf")); !os.IsNotExist(err) {
				t.Fatal("disabled extra kept")
			}
			if _, err = os.Stat(filepath.Join(s.output, "unrelated.conf")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestScannerSelection(t *testing.T) {
	for _, tc := range []struct{ command, binary string }{
		{"scan -p awg -conf warp.conf", "warpscout"},
		{"scan -p awg -tg-only -conf warp.conf", "warpscout-tg"},
		{"scan --tg -conf warp.conf", "warpscout-tg"},
		{"scan -tg=true -conf warp.conf", "warpscout-tg"},
		{"scan --tg-only=false -conf warp.conf", "warpscout-tg"},
		{"scan -conf tg.conf", "warpscout"},
		{"scan -conf '-tg'", "warpscout"},
		{"scan -i1 '-tg-only' -conf warp.conf", "warpscout"},
		{"warpscout scan -tg-only -conf warp.conf", "warpscout"},
		{"warpscout-tg scan -conf warp.conf", "warpscout-tg"},
		{"scan -p awg -tg-only -P -tun-ping-count 20 -n 20 -jt 3 -t 3 -exclude-node DME -conf warp.conf", "warpscout-tg"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Setenv("RUN_MODE", "")
			t.Setenv("SCAN_COMMAND", tc.command)
			t.Setenv("INTERVAL_SECONDS", "0")
			s, err := readSettings()
			if err != nil {
				t.Fatal(err)
			}
			if s.binary != tc.binary || s.mode != "auto" || s.args[0] != "scan" {
				t.Fatal(s)
			}
			original, _ := splitArgs(tc.command)
			if original[0] != "scan" {
				original = original[1:]
			}
			if strings.Join(s.args, "\x00") != strings.Join(original, "\x00") {
				t.Fatal("scanner arguments changed")
			}
		})
	}
	for _, command := range []string{"sh -c anything", "warpscout find-junk", "/usr/local/bin/warpscout scan -conf warp.conf", "warpscout"} {
		args, _ := splitArgs(command)
		if _, _, err := selectScanner(args); err == nil {
			t.Fatal("accepted", command)
		}
	}
}

func TestManualMode(t *testing.T) {
	t.Setenv("RUN_MODE", "manual")
	t.Setenv("SCAN_COMMAND", "")
	t.Setenv("INTERVAL_SECONDS", "invalid")
	t.Setenv("EXTRA_CONFIG_COUNT", "invalid")
	s, err := readSettings()
	if err != nil || s.mode != "manual" {
		t.Fatal(s, err)
	}
	t.Setenv("RUN_MODE", "invalid")
	if _, err = readSettings(); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

