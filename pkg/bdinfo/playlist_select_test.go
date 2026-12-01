// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package bdinfo_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/autobrr/go-bdinfo/internal/fs/udf"
	"github.com/autobrr/go-bdinfo/pkg/bdinfo"
	"github.com/autobrr/go-bdinfo/pkg/bdinfo/video"
)

// writeMultiPlaylistDiscFixture builds a minimal 3-playlist disc where each
// playlist (00001..00003.MPLS) maps to its own distinct clip (00001..00003.M2TS).
func writeMultiPlaylistDiscFixture(t *testing.T, root string) {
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
		binary.BigEndian.PutUint32(seq[18:], 90000)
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

	buildMPLS := func(clipID string, out45 uint32) []byte {
		playlist := make([]byte, 64)
		copy(playlist, "MPLS0200")
		binary.BigEndian.PutUint32(playlist[8:], 64)
		list := make([]byte, 6)
		list[3] = 1
		item := make([]byte, 32)
		copy(item, clipID+"M2TS")
		item[10] = 5
		item[11] = 7
		binary.BigEndian.PutUint32(item[12:], 1)
		binary.BigEndian.PutUint32(item[16:], out45)
		stn := make([]byte, 14)
		stn[2] = 1
		stn = append(stn, 3, 1, 0x10, 0x11, 4, 0x24, 0x61, 0x30, 0)
		item = append(item, 0, byte(len(stn)))
		item = append(item, stn...)
		list = append(list, 0, byte(len(item)))
		list = append(list, item...)
		playlist = append(playlist, 0, 0, byte(len(list)>>8), byte(len(list)))
		playlist = append(playlist, list...)
		binary.BigEndian.PutUint32(playlist[12:], uint32(len(playlist)))
		playlist = append(playlist, 0, 0, 0, 2, 0, 0)
		return playlist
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

	clips := []struct {
		id      string
		out45   uint32
		payload byte
	}{
		{id: "00001", out45: 45001, payload: 0x11},
		{id: "00002", out45: 67501, payload: 0x22},
		{id: "00003", out45: 90001, payload: 0x33},
	}
	for _, c := range clips {
		write("CLIPINF/"+c.id+".clpi", buildCLPI())
		write("PLAYLIST/"+c.id+".mpls", buildMPLS(c.id, c.out45))
		write("STREAM/"+c.id+".m2ts", buildM2TS(c.payload))
	}
}

func multiPlaylistFixtureISO(t *testing.T, root string) string {
	t.Helper()
	const sector = 2048
	image := make([]byte, 340*sector)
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
	put(257, udf.PartitionDescriptor{DescriptorTag: udf.Tag{TagIdentifier: udf.TagPartition}, PartitionStartingLocation: 300, PartitionLength: 40}, nil)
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
		{name: "PLAYLIST", block: 3, dir: true, children: []int{5, 6, 7}},
		{name: "CLIPINF", block: 4, dir: true, children: []int{8, 9, 10}},
		{name: "STREAM", block: 5, dir: true, children: []int{11, 12, 13}},
		{name: "00001.mpls", parent: "PLAYLIST", block: 6},
		{name: "00002.mpls", parent: "PLAYLIST", block: 7},
		{name: "00003.mpls", parent: "PLAYLIST", block: 8},
		{name: "00001.clpi", parent: "CLIPINF", block: 9},
		{name: "00002.clpi", parent: "CLIPINF", block: 10},
		{name: "00003.clpi", parent: "CLIPINF", block: 11},
		{name: "00001.m2ts", parent: "STREAM", block: 12},
		{name: "00002.m2ts", parent: "STREAM", block: 13},
		{name: "00003.m2ts", parent: "STREAM", block: 14},
	}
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
			dataBlock := uint32(16 + i - 5)
			var ad bytes.Buffer
			_ = binary.Write(&ad, binary.LittleEndian, udf.ShortAD{ExtentLength: uint32(len(n.data)), ExtentPosition: dataBlock})
			put(300+int(n.block), udf.FileEntry{DescriptorTag: udf.Tag{TagIdentifier: udf.TagFile}, ICBTag: udf.ICBTag{FileType: 5}, InformationLength: uint64(len(n.data)), LengthOfAllocationDescriptors: 8}, ad.Bytes())
			copy(image[(300+int(dataBlock))*sector:], n.data)
		}
	}
	path := filepath.Join(t.TempDir(), "multi.iso")
	if err := os.WriteFile(path, image, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMultiPlaylistSelection_RunAndDiscover(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "DISC")
	writeMultiPlaylistDiscFixture(t, folder)
	iso := multiPlaylistFixtureISO(t, folder)

	for _, tc := range []struct {
		name string
		path string
	}{
		{name: "folder", path: folder},
		{name: "iso", path: iso},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := bdinfo.DefaultSettings(".")
			cfg.FilterLoopingPlaylists = false
			cfg.FilterShortPlaylists = false
			cfg.PlaylistsOnly = []string{"playlist/00003.mpls", "00001", "00003.MPLS"}

			discovered, err := bdinfo.DiscoverPlaylists(t.Context(), bdinfo.Options{
				Path:            tc.path,
				Settings:        cfg,
				IncludeTimeline: true,
			})
			if err != nil {
				t.Fatalf("DiscoverPlaylists() error = %v", err)
			}
			gotDiscovered := make([]string, 0, len(discovered.Playlists))
			for _, p := range discovered.Playlists {
				gotDiscovered = append(gotDiscovered, p.Name)
			}
			wantOrder := []string{"00003.MPLS", "00001.MPLS"}
			if !slices.Equal(gotDiscovered, wantOrder) {
				t.Fatalf("discovered playlists = %v, want %v", gotDiscovered, wantOrder)
			}
			if len(discovered.Timelines) != 2 {
				t.Fatalf("discovered timelines = %d, want 2", len(discovered.Timelines))
			}

			var scannedSources []string
			res, err := bdinfo.Run(t.Context(), bdinfo.Options{
				Path:            tc.path,
				Settings:        cfg,
				IncludeTimeline: true,
				VideoConsumer: func(_ context.Context, info video.StreamInfo) (video.Consumer, error) {
					scannedSources = append(scannedSources, info.Source.LogicalClip)
					return &recorder{}, nil
				},
			})
			if err != nil {
				t.Fatalf("Run() error = %v", err)
			}

			slices.Sort(scannedSources)
			wantSources := []string{"00001.M2TS", "00003.M2TS"}
			if !slices.Equal(scannedSources, wantSources) {
				t.Fatalf("scanned sources = %v, want %v (00002.M2TS must not be scanned)", scannedSources, wantSources)
			}
			if len(res.Playlists) != 2 {
				t.Fatalf("result playlists = %d, want 2", len(res.Playlists))
			}
			for _, block := range []struct {
				label string
				text  string
			}{
				{label: "Report", text: res.Report},
				{label: "QuickSummary", text: res.QuickSummary},
				{label: "ForumsBlock", text: res.ForumsBlock},
			} {
				if !strings.Contains(block.text, "00001.MPLS") || !strings.Contains(block.text, "00003.MPLS") {
					t.Fatalf("%s missing selected playlists:\n%s", block.label, block.text)
				}
				if strings.Contains(block.text, "00002.MPLS") {
					t.Fatalf("%s unexpectedly includes unselected playlist 00002.MPLS:\n%s", block.label, block.text)
				}
			}
		})
	}
}

func TestPlaylistSelection_BackwardCompatAndMissingErrors(t *testing.T) {
	root := filepath.Join(t.TempDir(), "DISC")
	writeMultiPlaylistDiscFixture(t, root)

	t.Run("PlaylistOnly single normalized", func(t *testing.T) {
		cfg := bdinfo.DefaultSettings(".")
		cfg.FilterLoopingPlaylists = false
		cfg.FilterShortPlaylists = false
		cfg.PlaylistOnly = "00002"

		res, err := bdinfo.DiscoverPlaylists(t.Context(), bdinfo.Options{Path: root, Settings: cfg})
		if err != nil {
			t.Fatalf("DiscoverPlaylists() error = %v", err)
		}
		if len(res.Playlists) != 1 || res.Playlists[0].Name != "00002.MPLS" {
			t.Fatalf("playlists = %+v, want [00002.MPLS]", res.Playlists)
		}
	})

	t.Run("combined PlaylistOnly and PlaylistsOnly deduplicated", func(t *testing.T) {
		cfg := bdinfo.DefaultSettings(".")
		cfg.PlaylistOnly = "00001.mpls"
		cfg.PlaylistsOnly = []string{"00002,00001", "00002.MPLS"}

		res, err := bdinfo.DiscoverPlaylists(t.Context(), bdinfo.Options{Path: root, Settings: cfg})
		if err != nil {
			t.Fatalf("DiscoverPlaylists() error = %v", err)
		}
		if len(res.Playlists) != 2 || res.Playlists[0].Name != "00001.MPLS" || res.Playlists[1].Name != "00002.MPLS" {
			t.Fatalf("playlists = %+v, want [00001.MPLS 00002.MPLS]", res.Playlists)
		}
	})

	t.Run("explicit selection without names", func(t *testing.T) {
		cfg := bdinfo.DefaultSettings(".")
		cfg.PlaylistOnly = ","
		if _, err := bdinfo.Run(t.Context(), bdinfo.Options{Path: root, Settings: cfg}); err == nil {
			t.Error("Run accepted comma-only selection")
		}
		cfg.PlaylistOnly = ""
		cfg.PlaylistsOnly = []string{" "}
		if _, err := bdinfo.DiscoverPlaylists(t.Context(), bdinfo.Options{Path: root, Settings: cfg}); err == nil {
			t.Error("DiscoverPlaylists accepted whitespace-only selection")
		}
	})

	t.Run("single missing playlist", func(t *testing.T) {
		cfg := bdinfo.DefaultSettings(".")
		cfg.PlaylistsOnly = []string{"00001", "00099"}

		_, err := bdinfo.Run(t.Context(), bdinfo.Options{Path: root, Settings: cfg})
		if err == nil || !strings.Contains(err.Error(), "playlist not found: 00099.MPLS") {
			t.Fatalf("err = %v, want playlist not found: 00099.MPLS", err)
		}
	})

	t.Run("multiple missing playlists", func(t *testing.T) {
		cfg := bdinfo.DefaultSettings(".")
		cfg.PlaylistsOnly = []string{"00098", "00001", "00099.mpls"}

		_, err := bdinfo.DiscoverPlaylists(t.Context(), bdinfo.Options{Path: root, Settings: cfg})
		if err == nil || !strings.Contains(err.Error(), "playlists not found: 00098.MPLS, 00099.MPLS") {
			t.Fatalf("err = %v, want playlists not found: 00098.MPLS, 00099.MPLS", err)
		}
	})

	t.Run("HasLoops exposed on PlaylistInfo", func(t *testing.T) {
		loopDisc := discFixture(t) // writeDiscFixture repeats 00001.M2TS at identical In45
		cfg := bdinfo.DefaultSettings(".")
		cfg.FilterLoopingPlaylists = false
		cfg.FilterShortPlaylists = false

		res, err := bdinfo.DiscoverPlaylists(t.Context(), bdinfo.Options{Path: loopDisc, Settings: cfg})
		if err != nil {
			t.Fatalf("DiscoverPlaylists() error = %v", err)
		}
		if len(res.Playlists) == 0 || !res.Playlists[0].HasLoops {
			t.Fatalf("expected HasLoops=true on looping fixture, got %+v", res.Playlists)
		}
	})
}
