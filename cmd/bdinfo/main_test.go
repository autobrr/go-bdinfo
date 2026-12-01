// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/autobrr/go-bdinfo/internal/bdrom"
	"github.com/autobrr/go-bdinfo/internal/fs/udf"
)

func TestNormalizeArgs_BoolValueTokens(t *testing.T) {
	in := []string{"-m", "true", "-q", "false", "--enablessif", "TRUE", "--summaryonly", "false", "--progress", "TRUE"}
	got := normalizeArgs(in)
	want := []string{
		"--generatetextsummary=true",
		"--includeversionandnotes=false",
		"--enablessif=true",
		"--summaryonly=false",
		"--progress=true",
	}
	if len(got) != len(want) {
		t.Fatalf("len=%d want=%d; got=%q", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("idx=%d got=%q want=%q (all=%q)", i, got[i], want[i], got)
		}
	}
}

func TestNormalizePlaylistName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "no extension", input: "00000", want: "00000.MPLS"},
		{name: "with extension", input: "00000.mpls", want: "00000.MPLS"},
		{name: "path like", input: "PLAYLIST/00000.mpls", want: "00000.MPLS"},
		{name: "whitespace", input: "  00001.mpls  ", want: "00001.MPLS"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizePlaylistName(tt.input)
			if got != tt.want {
				t.Fatalf("normalizePlaylistName(%q)=%q want=%q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFilterROMToPlaylist(t *testing.T) {
	rom := &bdrom.BDROM{
		PlaylistFiles: map[string]*bdrom.PlaylistFile{
			"00000.MPLS": {Name: "00000.MPLS"},
			"00001.MPLS": {Name: "00001.MPLS"},
		},
		PlaylistOrder: []string{"00000.MPLS", "00001.MPLS"},
	}

	if err := filterROMToPlaylist(rom, "playlist/00001.mpls"); err != nil {
		t.Fatalf("filterROMToPlaylist() error = %v", err)
	}

	if len(rom.PlaylistFiles) != 1 {
		t.Fatalf("playlist files len = %d want = 1", len(rom.PlaylistFiles))
	}
	if _, ok := rom.PlaylistFiles["00001.MPLS"]; !ok {
		t.Fatalf("filtered playlist 00001.MPLS not found")
	}
	if len(rom.PlaylistOrder) != 1 || rom.PlaylistOrder[0] != "00001.MPLS" {
		t.Fatalf("playlist order = %q want = [00001.MPLS]", strings.Join(rom.PlaylistOrder, ","))
	}
}

func TestFilterROMToPlaylist_Missing(t *testing.T) {
	rom := &bdrom.BDROM{
		PlaylistFiles: map[string]*bdrom.PlaylistFile{
			"00000.MPLS": {Name: "00000.MPLS"},
		},
		PlaylistOrder: []string{"00000.MPLS"},
	}

	err := filterROMToPlaylist(rom, "00077")
	if err == nil {
		t.Fatal("expected error for missing playlist")
	}
	if !strings.Contains(err.Error(), "playlist not found") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestFormatPercent(t *testing.T) {
	if got := formatPercent(5, 10); got != "50.0%" {
		t.Fatalf("formatPercent got=%q", got)
	}
	if got := formatPercent(1, 0); got != "100.0%" {
		t.Fatalf("formatPercent total=0 got=%q", got)
	}
}

func TestFormatBytePercent(t *testing.T) {
	if got := formatBytePercent(25, 100); got != "25.0%" {
		t.Fatalf("formatBytePercent got=%q", got)
	}
	if got := formatBytePercent(100, 0); got != "100.0%" {
		t.Fatalf("formatBytePercent total=0 got=%q", got)
	}
}

func TestFormatETA(t *testing.T) {
	if got := formatETA(65 * time.Second); got != "01:05" {
		t.Fatalf("formatETA short got=%q", got)
	}
	if got := formatETA((1 * time.Hour) + (2 * time.Minute) + (3 * time.Second)); got != "1:02:03" {
		t.Fatalf("formatETA long got=%q", got)
	}
}

func TestFormatReadSpeed(t *testing.T) {
	if got := formatReadSpeed(0); got != "--" {
		t.Fatalf("formatReadSpeed zero got=%q", got)
	}
	if got := formatReadSpeed(1024 * 1024); got != "1.00 MB/s" {
		t.Fatalf("formatReadSpeed oneMB got=%q", got)
	}
}

func TestParsePlaylistArgs(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  []string
	}{
		{name: "empty", input: nil, want: nil},
		{name: "only whitespace and commas", input: []string{"", " , , "}, want: nil},
		{name: "single normalized", input: []string{"00001"}, want: []string{"00001.MPLS"}},
		{name: "comma separated", input: []string{"00001.mpls, 00002"}, want: []string{"00001.MPLS", "00002.MPLS"}},
		{name: "repeated and deduplicated preserving order", input: []string{"playlist/00003.mpls,00001", "00003", "00002.mpls,00001.MPLS"}, want: []string{"00003.MPLS", "00001.MPLS", "00002.MPLS"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parsePlaylistArgs(tt.input)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("parsePlaylistArgs(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFilterROMToPlaylists_MultipleAndMissing(t *testing.T) {
	rom := &bdrom.BDROM{
		PlaylistFiles: map[string]*bdrom.PlaylistFile{
			"00000.MPLS": {Name: "00000.MPLS"},
			"00001.MPLS": {Name: "00001.MPLS"},
			"00002.MPLS": {Name: "00002.MPLS"},
		},
		PlaylistOrder: []string{"00000.MPLS", "00001.MPLS", "00002.MPLS"},
	}

	if err := filterROMToPlaylists(rom, []string{"00002,playlist/00000.mpls", "00002.MPLS"}); err != nil {
		t.Fatalf("filterROMToPlaylists() error = %v", err)
	}
	wantOrder := []string{"00002.MPLS", "00000.MPLS"}
	if !slices.Equal(rom.PlaylistOrder, wantOrder) {
		t.Fatalf("playlist order = %v, want %v", rom.PlaylistOrder, wantOrder)
	}
	if len(rom.PlaylistFiles) != 2 {
		t.Fatalf("playlist files len = %d, want 2", len(rom.PlaylistFiles))
	}

	err := filterROMToPlaylists(rom, []string{"00002", "00077", "00088.mpls"})
	if err == nil || !strings.Contains(err.Error(), "playlists not found: 00077.MPLS, 00088.MPLS") {
		t.Fatalf("err = %v, want playlists not found: 00077.MPLS, 00088.MPLS", err)
	}
}

type cliFixtureSpec struct {
	id         string
	clipIDs    []string
	in45       []uint32
	out45      []uint32
	angleClips []string // optional alternate angle clip for play item 0
}

func writeCLIDiscFixture(t *testing.T, root string) {
	t.Helper()
	writeCustomCLIDiscFixture(t, root, []cliFixtureSpec{
		{id: "00001", clipIDs: []string{"00001"}, in45: []uint32{1}, out45: []uint32{45001}},
		{id: "00002", clipIDs: []string{"00002"}, in45: []uint32{1}, out45: []uint32{67501}},
		{id: "00003", clipIDs: []string{"00003"}, in45: []uint32{1}, out45: []uint32{90001}},
	})
}

func writeCustomCLIDiscFixture(t *testing.T, root string, playlists []cliFixtureSpec) {
	t.Helper()
	for _, dir := range []string{"PLAYLIST", "CLIPINF", "STREAM"} {
		if err := os.MkdirAll(filepath.Join(root, "BDMV", dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, "BDMV", filepath.FromSlash(name)), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	buildCLPI := func() []byte {
		clpi := make([]byte, 60)
		copy(clpi, "HDMV0200")
		binary.BigEndian.PutUint32(clpi[8:], 60)
		binary.BigEndian.PutUint32(clpi[40:], 16)
		binary.BigEndian.PutUint32(clpi[56:], 2)
		seq := make([]byte, 22)
		seq[1] = 1
		seq[6] = 1
		seq[7] = 7
		binary.BigEndian.PutUint16(seq[8:], 0x1001)
		binary.BigEndian.PutUint32(seq[18:], 180000)
		clpi = append(clpi, 0, 0, 0, 22)
		clpi = append(clpi, seq...)
		binary.BigEndian.PutUint32(clpi[12:], uint32(len(clpi)))
		program := make([]byte, 20)
		program[1] = 1
		program[8] = 1
		program[10] = 0x10
		program[11] = 0x11
		program[12] = 4
		program[13] = 0x24
		program[14] = 0x61
		program[15] = 0x30
		clpi = append(clpi, 0, 0, 0, 20)
		clpi = append(clpi, program...)
		return clpi
	}

	buildM2TS := func(payload byte) []byte {
		pes := []byte{0, 0, 1, 0xe0, 0, 6, 0x80, 0, 0, payload, payload, payload}
		var transport []byte
		for cc := byte(0); cc < 2; cc++ {
			p := make([]byte, 192)
			p[4] = 0x47
			p[5] = 0x50
			p[6] = 0x11
			p[7] = 0x30 | cc
			p[8] = byte(183 - len(pes))
			for j := 10; j < 192-len(pes); j++ {
				p[j] = 0xff
			}
			copy(p[len(p)-len(pes):], pes)
			transport = append(transport, p...)
		}
		return transport
	}

	createdClips := make(map[string]bool)
	ensureClip := func(id string, payload byte) {
		if createdClips[id] {
			return
		}
		createdClips[id] = true
		write("CLIPINF/"+id+".clpi", buildCLPI())
		write("STREAM/"+id+".m2ts", buildM2TS(payload))
	}

	for idx, spec := range playlists {
		playlist := make([]byte, 64)
		copy(playlist, "MPLS0200")
		binary.BigEndian.PutUint32(playlist[8:], 64)
		list := make([]byte, 6)
		binary.BigEndian.PutUint16(list[2:4], uint16(len(spec.clipIDs)))
		for i, clipID := range spec.clipIDs {
			ensureClip(clipID, byte(0x10+idx+i))
			item := make([]byte, 32)
			copy(item, clipID+"M2TS")
			flags := byte(5) // connection condition 5
			if i == 0 && len(spec.angleClips) > 0 {
				flags |= 0x10 // multi-angle flag
			}
			item[10] = flags
			item[11] = 7 // STC ID
			binary.BigEndian.PutUint32(item[12:], spec.in45[i])
			binary.BigEndian.PutUint32(item[16:], spec.out45[i])
			if i == 0 && len(spec.angleClips) > 0 {
				item = append(item, byte(1+len(spec.angleClips)), 0x01) // seamless=true, differentAudio=false
				for j, angleClip := range spec.angleClips {
					ensureClip(angleClip, byte(0x80+j))
					entry := make([]byte, 10)
					copy(entry, angleClip+"M2TS")
					entry[9] = 7
					item = append(item, entry...)
				}
			}
			stn := make([]byte, 14)
			stn[2] = 1
			stn = append(stn, 3, 1, 0x10, 0x11, 4, 0x24, 0x61, 0x30, 0)
			item = append(item, 0, byte(len(stn)))
			item = append(item, stn...)
			list = append(list, byte(len(item)>>8), byte(len(item)))
			list = append(list, item...)
		}
		playlist = append(playlist, 0, 0, byte(len(list)>>8), byte(len(list)))
		playlist = append(playlist, list...)
		binary.BigEndian.PutUint32(playlist[12:], uint32(len(playlist)))
		playlist = append(playlist, 0, 0, 0, 2, 0, 0)
		write("PLAYLIST/"+spec.id+".mpls", playlist)
	}
}

func buildCLIFixtureISO(t *testing.T, root string) string {
	t.Helper()
	const sector = 2048
	image := make([]byte, 360*sector)
	put := func(block int, v any, extra []byte) {
		t.Helper()
		var b bytes.Buffer
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
		b.Write(extra)
		if b.Len() > sector {
			t.Fatal("fixture block overflow")
		}
		copy(image[block*sector:], b.Bytes())
	}
	copy(image[16*sector+1:], "NSR03")
	put(256, udf.AnchorVolumeDescriptorPointer{DescriptorTag: udf.Tag{TagIdentifier: udf.TagAnchorVolume}, MainVolumeDescriptorSequenceExtent: udf.ExtentAD{Location: 257, Length: sector * 3}}, nil)
	put(257, udf.PartitionDescriptor{DescriptorTag: udf.Tag{TagIdentifier: udf.TagPartition}, PartitionStartingLocation: 300, PartitionLength: 60}, nil)
	lvd := udf.LogicalVolumeDescriptor{DescriptorTag: udf.Tag{TagIdentifier: udf.TagLogicalVolume}, LogicalBlockSize: sector, MapTableLength: 6, NumberOfPartitionMaps: 1}
	var contents bytes.Buffer
	_ = binary.Write(&contents, binary.LittleEndian, udf.LongAD{ExtentLength: sector, ExtentLocation: udf.LBAddr{LogicalBlockNumber: 0}})
	copy(lvd.LogicalVolumeContentsUse[:], contents.Bytes())
	put(258, lvd, []byte{1, 6, 1, 0, 0, 0})
	put(259, udf.Tag{TagIdentifier: udf.TagTerminating}, nil)
	put(300, udf.FileSetDescriptor{DescriptorTag: udf.Tag{TagIdentifier: udf.TagFileSet}, RootDirectoryICB: udf.LongAD{ExtentLength: sector, ExtentLocation: udf.LBAddr{LogicalBlockNumber: 1}}}, nil)

	type node struct {
		name     string
		parent   string
		block    uint32
		dir      bool
		data     []byte
		children []int
	}
	nodes := []node{
		{block: 1, dir: true, children: []int{1}},
		{name: "BDMV", block: 2, dir: true, children: []int{2, 3, 4}},
		{name: "PLAYLIST", block: 3, dir: true},
		{name: "CLIPINF", block: 4, dir: true},
		{name: "STREAM", block: 5, dir: true},
	}
	nextBlock := uint32(6)
	for parentIdx, dirName := range []string{"PLAYLIST", "CLIPINF", "STREAM"} {
		entries, err := os.ReadDir(filepath.Join(root, "BDMV", dirName))
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			idx := len(nodes)
			nodes = append(nodes, node{name: entry.Name(), parent: dirName, block: nextBlock})
			nextBlock++
			nodes[2+parentIdx].children = append(nodes[2+parentIdx].children, idx)
		}
	}

	nextDataBlock := nextBlock + 2
	for i := range nodes {
		n := &nodes[i]
		if n.dir {
			for _, child := range n.children {
				c := nodes[child]
				name := append([]byte{8}, []byte(c.name)...)
				fid := make([]byte, (38+len(name)+3)&^3)
				binary.LittleEndian.PutUint16(fid, udf.TagFileIdentifier)
				binary.LittleEndian.PutUint16(fid[16:], 1)
				if c.dir {
					fid[18] = 2
				}
				fid[19] = byte(len(name))
				binary.LittleEndian.PutUint32(fid[20:], sector)
				binary.LittleEndian.PutUint32(fid[24:], c.block)
				copy(fid[38:], name)
				n.data = append(n.data, fid...)
			}
			put(300+int(n.block), udf.FileEntry{DescriptorTag: udf.Tag{TagIdentifier: udf.TagFile}, ICBTag: udf.ICBTag{Flags: 3, FileType: 4}, InformationLength: uint64(len(n.data)), LengthOfAllocationDescriptors: uint32(len(n.data))}, n.data)
		} else {
			var err error
			n.data, err = os.ReadFile(filepath.Join(root, "BDMV", n.parent, n.name))
			if err != nil {
				t.Fatal(err)
			}
			dataBlock := nextDataBlock
			nextDataBlock++
			var ad bytes.Buffer
			_ = binary.Write(&ad, binary.LittleEndian, udf.ShortAD{ExtentLength: uint32(len(n.data)), ExtentPosition: dataBlock})
			put(300+int(n.block), udf.FileEntry{DescriptorTag: udf.Tag{TagIdentifier: udf.TagFile}, ICBTag: udf.ICBTag{FileType: 5}, InformationLength: uint64(len(n.data)), LengthOfAllocationDescriptors: 8}, ad.Bytes())
			copy(image[(300+int(dataBlock))*sector:], n.data)
		}
	}

	path := filepath.Join(t.TempDir(), "fixture.iso")
	if err := os.WriteFile(path, image, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runCLIForTest(args ...string) (stdout string, stderr string, err error) {
	cmd := newRootCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(normalizeArgs(args))
	err = cmd.Execute()
	return outBuf.String(), errBuf.String(), err
}

func TestCLI_PlaylistSelection(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "SERIES_DISC")
	writeCLIDiscFixture(t, folder)
	iso := buildCLIFixtureISO(t, folder)

	for _, source := range []struct {
		name string
		path string
	}{
		{name: "folder", path: folder},
		{name: "iso", path: iso},
	} {
		t.Run(source.name+"/single", func(t *testing.T) {
			stdout, stderr, err := runCLIForTest(source.path, "--playlist", "00002.mpls", "--filtershortplaylist=false", "--stdout")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(stdout, "PLAYLIST: 00002.MPLS") || strings.Contains(stdout, "PLAYLIST: 00001.MPLS") || strings.Contains(stdout, "PLAYLIST: 00003.MPLS") {
				t.Fatalf("unexpected stdout:\n%s", stdout)
			}
			if !strings.Contains(stderr, "Scan complete.") {
				t.Fatalf("expected Scan complete. on stderr, got %q", stderr)
			}
		})

		t.Run(source.name+"/comma_separated_full_report", func(t *testing.T) {
			stdout, _, err := runCLIForTest(source.path, "--playlist", "00001,00003.mpls", "--filtershortplaylist=false", "--stdout")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(stdout, "PLAYLIST: 00001.MPLS") || !strings.Contains(stdout, "PLAYLIST: 00003.MPLS") {
				t.Fatalf("missing selected playlists in stdout:\n%s", stdout)
			}
			if strings.Contains(stdout, "PLAYLIST: 00002.MPLS") {
				t.Fatalf("unselected playlist 00002.MPLS appeared in stdout:\n%s", stdout)
			}
			if !strings.Contains(stdout, "QUICK SUMMARY:") {
				t.Fatalf("expected QUICK SUMMARY in full report:\n%s", stdout)
			}
		})

		t.Run(source.name+"/repeated_summaryonly_dash_o", func(t *testing.T) {
			stdout, _, err := runCLIForTest(source.path, "--playlist", "00001.mpls", "--playlist", "00003", "--playlist", "00001", "--summaryonly", "--main", "--filtershortplaylist=false", "-o", "-")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if strings.Count(stdout, "QUICK SUMMARY:") != 2 {
				t.Fatalf("expected 2 QUICK SUMMARY blocks (deduplicated), got:\n%s", stdout)
			}
			if !strings.Contains(stdout, "Playlist: 00001.MPLS") || !strings.Contains(stdout, "Playlist: 00003.MPLS") {
				t.Fatalf("missing selected playlists in summary:\n%s", stdout)
			}
			if strings.Contains(stdout, "Playlist: 00002.MPLS") {
				t.Fatalf("unselected playlist 00002.MPLS appeared in summary:\n%s", stdout)
			}
		})
	}

	t.Run("missing_playlist_error", func(t *testing.T) {
		_, _, err := runCLIForTest(folder, "--playlist", "00001,00099", "--stdout")
		if err == nil || !strings.Contains(err.Error(), "playlist not found: 00099.MPLS") {
			t.Fatalf("err = %v, want playlist not found: 00099.MPLS", err)
		}
	})

	t.Run("empty_playlist_error", func(t *testing.T) {
		_, _, err := runCLIForTest(folder, "--playlist", " , ", "--stdout")
		if err == nil || !strings.Contains(err.Error(), "--playlist requires at least one playlist name") {
			t.Fatalf("err = %v, want empty playlist error", err)
		}
	})
}
