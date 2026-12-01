// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFormatDurationHHMMSS(t *testing.T) {
	tests := []struct {
		seconds float64
		want    string
	}{
		{seconds: -5, want: "00:00:00"},
		{seconds: math.NaN(), want: "00:00:00"},
		{seconds: math.Inf(1), want: "00:00:00"},
		{seconds: 0, want: "00:00:00"},
		{seconds: 25, want: "00:00:25"},
		{seconds: 3661.9, want: "01:01:01"},
		{seconds: 36000, want: "10:00:00"},
	}
	for _, tt := range tests {
		if got := formatDurationHHMMSS(tt.seconds); got != tt.want {
			t.Fatalf("formatDurationHHMMSS(%v) = %q, want %q", tt.seconds, got, tt.want)
		}
	}
}

func TestNormalizeArgs_ListAndJSON(t *testing.T) {
	got := normalizeArgs([]string{"--list", "TRUE", "--json", "false"})
	want := []string{"--list=true", "--json=false"}
	if !slices.Equal(got, want) {
		t.Fatalf("normalizeArgs = %q, want %q", got, want)
	}
}

func writeListFixture(t *testing.T, root string) {
	t.Helper()
	// 1 second = 45,000 ticks at 45 kHz.
	const sec = 45000
	writeCustomCLIDiscFixture(t, root, []cliFixtureSpec{
		// 00001.MPLS: single clip, 25s -> valid under default 20s threshold.
		{
			id:      "00001",
			clipIDs: []string{"00001"},
			in45:    []uint32{1},
			out45:   []uint32{1 + 25*sec},
		},
		// 00002.MPLS: two distinct clips, 3s total -> short (invalid by default), non-looping.
		{
			id:      "00002",
			clipIDs: []string{"00001", "00002"},
			in45:    []uint32{1, 1},
			out45:   []uint32{1 + 1*sec, 1 + 2*sec},
		},
		// 00003.MPLS: looping playlist (same clip + same in45 repeated), 50s total.
		{
			id:      "00003",
			clipIDs: []string{"00001", "00001"},
			in45:    []uint32{1, 1},
			out45:   []uint32{1 + 25*sec, 1 + 25*sec},
		},
		// 00004.MPLS: multi-angle playlist (2 angles: 00004.M2TS + 00005.M2TS), 30s total.
		{
			id:         "00004",
			clipIDs:    []string{"00004"},
			in45:       []uint32{1},
			out45:      []uint32{1 + 30*sec},
			angleClips: []string{"00005"},
		},
	})

	// Ensure CLPI PresentationEnd45 covers 30s (1,350,001 ticks) so all timelines are complete.
	clpiDir := filepath.Join(root, "BDMV", "CLIPINF")
	entries, err := os.ReadDir(clpiDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		p := filepath.Join(clpiDir, entry.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		// SequenceInfo starts at byte 60 + 4(section len) = 64; PresentationEnd45 is at seq[18:22] => data[82:86].
		binary.BigEndian.PutUint32(data[82:86], 2000000)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCLI_ListTextAndJSON_FolderAndISO(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "TEST_DISC")
	writeListFixture(t, folder)
	iso := buildCLIFixtureISO(t, folder)

	// Run inside an empty working directory to prove --list writes no report files.
	workDir := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	var folderPlaylists []listPlaylist
	for _, source := range []struct {
		name string
		path string
	}{
		{name: "folder", path: folder},
		{name: "iso", path: iso},
	} {
		t.Run(source.name+"/text", func(t *testing.T) {
			stdout, stderr, err := runCLIForTest(source.path, "--list")
			if err != nil {
				t.Fatalf("--list error = %v", err)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr for --list without --progress, got %q", stderr)
			}
			for _, want := range []string{
				"Disc Label:",
				"Disc Size:",
				"PLAYLIST",
				"LENGTH",
				"SIZE",
				"VALID",
				"00001.MPLS",
				"00:00:25",
				"00002.MPLS",
				"00:00:03",
				"00003.MPLS",
				"00:00:50",
				"loop",
				"00004.MPLS",
				"00:00:30",
				"multi-angle",
			} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("--list text missing %q:\n%s", want, stdout)
				}
			}
			if strings.Contains(stdout, "Scan complete.") {
				t.Fatalf("--list stdout should not contain Scan complete.:\n%s", stdout)
			}
		})

		t.Run(source.name+"/json", func(t *testing.T) {
			stdout, stderr, err := runCLIForTest(source.path, "--list", "--json")
			if err != nil {
				t.Fatalf("--list --json error = %v", err)
			}
			if stderr != "" {
				t.Fatalf("expected empty stderr for --list --json, got %q", stderr)
			}

			var out listOutput
			if err := json.Unmarshal([]byte(stdout), &out); err != nil {
				t.Fatalf("invalid JSON output: %v\n%s", err, stdout)
			}
			if out.Disc.Path != source.path || out.Disc.SizeBytes == 0 {
				t.Fatalf("unexpected disc metadata: %+v", out.Disc)
			}
			if out.Scan != nil {
				t.Fatalf("unexpected scan warnings: %+v", out.Scan)
			}
			if len(out.Playlists) != 4 {
				t.Fatalf("len(playlists) = %d, want 4", len(out.Playlists))
			}

			// 00001.MPLS: single clip, 25s, valid.
			p1 := out.Playlists[0]
			if p1.Name != "00001.MPLS" || p1.Length != "00:00:25" || !p1.IsValid || p1.IsLoop || p1.HasMultipleAngles || p1.AngleCount != 1 {
				t.Fatalf("unexpected p1: %+v", p1)
			}
			if !slices.Equal(p1.ClipIDs, []string{"00001.M2TS"}) || p1.SizeBytes != 384 || !p1.Timeline.Complete || p1.Timeline.Duration45 != 25*45000 {
				t.Fatalf("unexpected p1 clips/timeline: %+v", p1)
			}

			// 00002.MPLS: multi-clip non-looping, 3s (short -> invalid by default).
			p2 := out.Playlists[1]
			if p2.Name != "00002.MPLS" || p2.Length != "00:00:03" || p2.IsValid || p2.IsLoop || p2.HasMultipleAngles || p2.AngleCount != 1 {
				t.Fatalf("unexpected p2: %+v", p2)
			}
			if !slices.Equal(p2.ClipIDs, []string{"00001.M2TS", "00002.M2TS"}) || len(p2.Clips) != 2 {
				t.Fatalf("unexpected p2 clips: %+v", p2)
			}
			if p2.Clips[0].Offset45 != 0 || p2.Clips[0].Duration45 != 45000 || p2.Clips[1].Offset45 != 45000 || p2.Clips[1].Duration45 != 90000 || p2.Timeline.Duration45 != 135000 {
				t.Fatalf("unexpected p2 45kHz timeline: %+v", p2)
			}

			// 00003.MPLS: looping playlist -> isLoop=true, isValid=false by default.
			p3 := out.Playlists[2]
			if p3.Name != "00003.MPLS" || p3.Length != "00:00:50" || p3.IsValid || !p3.IsLoop || p3.HasMultipleAngles {
				t.Fatalf("unexpected p3: %+v", p3)
			}
			if !slices.Equal(p3.ClipIDs, []string{"00001.M2TS", "00001.M2TS"}) {
				t.Fatalf("unexpected p3 clipIds: %v", p3.ClipIDs)
			}

			// 00004.MPLS: multi-angle -> hasMultipleAngles=true, angleCount=2.
			p4 := out.Playlists[3]
			if p4.Name != "00004.MPLS" || p4.Length != "00:00:30" || !p4.IsValid || p4.IsLoop || !p4.HasMultipleAngles || p4.AngleCount != 2 {
				t.Fatalf("unexpected p4: %+v", p4)
			}
			if len(p4.Clips) != 1 || p4.Clips[0].AngleCount != 2 || len(p4.Clips[0].Angles) != 2 {
				t.Fatalf("unexpected p4 clip angles: %+v", p4.Clips)
			}
			if p4.Clips[0].Angles[0].ClipID != "00004.M2TS" || p4.Clips[0].Angles[1].ClipID != "00005.M2TS" || !p4.Clips[0].Angles[1].Seamless {
				t.Fatalf("unexpected p4 angle entries: %+v", p4.Clips[0].Angles)
			}

			if source.name == "folder" {
				folderPlaylists = out.Playlists
			} else {
				// BDMV folder and UDF ISO must produce identical playlist views.
				wantBytes, _ := json.Marshal(folderPlaylists)
				gotBytes, _ := json.Marshal(out.Playlists)
				if string(wantBytes) != string(gotBytes) {
					t.Fatalf("folder vs ISO playlists mismatch:\nfolder: %s\niso:    %s", wantBytes, gotBytes)
				}
			}
		})
	}

	// Verify no report files were created in working directory.
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("--list unexpectedly wrote files in cwd: %v", entries)
	}
}

func TestCLI_ListWithFiltersAndPlaylistSelection(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "FILTER_DISC")
	writeListFixture(t, folder)

	t.Run("disable loop and short filters", func(t *testing.T) {
		stdout, _, err := runCLIForTest(folder, "--list", "--json", "--filterloopingplaylists=false", "--filtershortplaylist=false")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out listOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		for _, p := range out.Playlists {
			if !p.IsValid {
				t.Fatalf("expected %s to be valid when filters are disabled: %+v", p.Name, p)
			}
		}
	})

	t.Run("list narrowed by --playlist preserves order", func(t *testing.T) {
		stdout, _, err := runCLIForTest(folder, "--list", "--json", "--playlist", "00004,00001")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out listOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		if len(out.Playlists) != 2 || out.Playlists[0].Name != "00004.MPLS" || out.Playlists[1].Name != "00001.MPLS" {
			t.Fatalf("unexpected playlists: %+v", out.Playlists)
		}
	})

	t.Run("list skips M2TS payload reads", func(t *testing.T) {
		// Overwrite M2TS with non-TS zero bytes (still a multiple of 192 bytes).
		if err := os.WriteFile(filepath.Join(folder, "BDMV", "STREAM", "00001.m2ts"), make([]byte, 384), 0o644); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := runCLIForTest(folder, "--list", "--json", "--playlist", "00001")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out listOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		if len(out.Playlists) != 1 || !out.Playlists[0].Timeline.Complete {
			t.Fatalf("unexpected output: %+v", out)
		}
	})
}

func TestCLI_ListFlagValidationAndMultiDiscGuard(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "DISC")
	writeCLIDiscFixture(t, folder)

	t.Run("json without list", func(t *testing.T) {
		_, _, err := runCLIForTest(folder, "--json")
		if err == nil || !strings.Contains(err.Error(), "--json requires --list") {
			t.Fatalf("err = %v, want --json requires --list", err)
		}
	})

	incompatibleCases := []struct {
		flagArgs []string
		wantFlag string
	}{
		{flagArgs: []string{"-o", "out.txt"}, wantFlag: "--reportfilename"},
		{flagArgs: []string{"-r", t.TempDir()}, wantFlag: "--reportpath"},
		{flagArgs: []string{"--summaryonly"}, wantFlag: "--summaryonly"},
		{flagArgs: []string{"--forumsonly"}, wantFlag: "--forumsonly"},
		{flagArgs: []string{"--main"}, wantFlag: "--main"},
		{flagArgs: []string{"-z"}, wantFlag: "--printonlybigplaylist"},
		{flagArgs: []string{"-g"}, wantFlag: "--generatestreamdiagnostics"},
		{flagArgs: []string{"-e"}, wantFlag: "--extendedstreamdiagnostics"},
		{flagArgs: []string{"-m=false"}, wantFlag: "--generatetextsummary"},
		{flagArgs: []string{"-q=false"}, wantFlag: "--includeversionandnotes"},
		{flagArgs: []string{"-j"}, wantFlag: "--groupbytime"},
		{flagArgs: []string{"-k"}, wantFlag: "--keepstreamorder"},
	}

	for _, tc := range incompatibleCases {
		t.Run("list_with_"+strings.TrimPrefix(tc.wantFlag, "--"), func(t *testing.T) {
			args := append([]string{folder, "--list"}, tc.flagArgs...)
			_, _, err := runCLIForTest(args...)
			if err == nil || !strings.Contains(err.Error(), "--list cannot be combined with "+tc.wantFlag) {
				t.Fatalf("err = %v, want --list cannot be combined with %s", err, tc.wantFlag)
			}
		})
	}

	t.Run("list rejects parent directory with multiple discs", func(t *testing.T) {
		parent := t.TempDir()
		writeCLIDiscFixture(t, filepath.Join(parent, "Disc1"))
		writeCLIDiscFixture(t, filepath.Join(parent, "Disc2"))
		_, _, err := runCLIForTest(parent, "--list")
		if err == nil || !strings.Contains(err.Error(), "--list requires a single Blu-ray folder or ISO path") {
			t.Fatalf("err = %v, want multi-disc error", err)
		}
	})

	t.Run("same list from ancestor or BDMV", func(t *testing.T) {
		want, _, err := runCLIForTest(folder, "--list", "--json")
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{filepath.Dir(folder), filepath.Join(folder, "BDMV")} {
			got, _, err := runCLIForTest(path, "--list", "--json")
			if err != nil || got != want {
				t.Errorf("list for %s differs from disc root (err=%v)", path, err)
			}
		}
	})

	t.Run("reject mixed ISO and extracted disc", func(t *testing.T) {
		parent := t.TempDir()
		writeCLIDiscFixture(t, filepath.Join(parent, "Disc1"))
		if err := os.WriteFile(filepath.Join(parent, "Disc2.ISO"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := runCLIForTest(parent, "--list")
		if err == nil || !strings.Contains(err.Error(), "--list requires a single") {
			t.Fatalf("expected ambiguous source error, got %v", err)
		}
	})

	t.Run("list resolves directory containing a single ISO", func(t *testing.T) {
		isoDir := t.TempDir()
		iso := buildCLIFixtureISO(t, folder)
		data, err := os.ReadFile(iso)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(isoDir, "single.iso"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		stdout, _, err := runCLIForTest(isoDir, "--list", "--json")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		var out listOutput
		if err := json.Unmarshal([]byte(stdout), &out); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if len(out.Playlists) != 3 {
			t.Fatalf("len(playlists) = %d, want 3", len(out.Playlists))
		}
	})
}
