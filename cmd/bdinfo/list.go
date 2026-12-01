// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/pflag"

	"github.com/autobrr/go-bdinfo/internal/settings"
	"github.com/autobrr/go-bdinfo/internal/util"
	bdinfo "github.com/autobrr/go-bdinfo/pkg/bdinfo"
)

type listOutput struct {
	Disc      listDisc       `json:"disc"`
	Playlists []listPlaylist `json:"playlists"`
	Scan      *listScan      `json:"scan,omitempty"`
}

type listDisc struct {
	Path      string `json:"path"`
	Title     string `json:"title"`
	Label     string `json:"label"`
	SizeBytes uint64 `json:"sizeBytes"`
	IsBDPlus  bool   `json:"isBDPlus"`
	IsBDJava  bool   `json:"isBDJava"`
	IsDBOX    bool   `json:"isDBOX"`
	IsPSP     bool   `json:"isPSP"`
	Is3D      bool   `json:"is3D"`
	Is50Hz    bool   `json:"is50Hz"`
	IsUHD     bool   `json:"isUHD"`
}

type listPlaylist struct {
	Name              string       `json:"name"`
	LengthSeconds     float64      `json:"lengthSeconds"`
	Length            string       `json:"length"`
	SizeBytes         uint64       `json:"sizeBytes"`
	TotalBitrateBps   uint64       `json:"totalBitrateBps"`
	IsValid           bool         `json:"isValid"`
	HasHiddenTracks   bool         `json:"hasHiddenTracks"`
	HasMultipleAngles bool         `json:"hasMultipleAngles"`
	AngleCount        int          `json:"angleCount"`
	IsLoop            bool         `json:"isLoop"`
	ClipIDs           []string     `json:"clipIds"`
	Clips             []listClip   `json:"clips"`
	Timeline          listTimeline `json:"timeline"`
}

type listClip struct {
	Index               int         `json:"index"`
	ClipID              string      `json:"clipId"`
	SourcePath          string      `json:"sourcePath"`
	SourceKind          string      `json:"sourceKind"`
	In45                uint32      `json:"in45"`
	Out45               uint32      `json:"out45"`
	Offset45            uint64      `json:"offset45"`
	Duration45          uint64      `json:"duration45"`
	ConnectionCondition uint8       `json:"connectionCondition"`
	AngleCount          int         `json:"angleCount"`
	Angles              []listAngle `json:"angles"`
	Error               string      `json:"error,omitempty"`
}

type listAngle struct {
	Index          int    `json:"index"`
	ClipID         string `json:"clipId"`
	SourcePath     string `json:"sourcePath"`
	SourceKind     string `json:"sourceKind"`
	STCID          uint8  `json:"stcId"`
	DifferentAudio bool   `json:"differentAudio"`
	Seamless       bool   `json:"seamless"`
	Error          string `json:"error,omitempty"`
}

type listTimeline struct {
	Duration45 uint64 `json:"duration45"`
	Complete   bool   `json:"complete"`
	Error      string `json:"error,omitempty"`
}

type listScan struct {
	ScanError  string            `json:"scanError,omitempty"`
	FileErrors map[string]string `json:"fileErrors,omitempty"`
}

var listIncompatibleFlags = []string{
	"reportfilename",
	"reportpath",
	"summaryonly",
	"forumsonly",
	"main",
	"printonlybigplaylist",
	"generatestreamdiagnostics",
	"extendedstreamdiagnostics",
	"generatetextsummary",
	"includeversionandnotes",
	"groupbytime",
	"keepstreamorder",
}

func validateListFlags(flags *pflag.FlagSet, listMode bool, jsonMode bool) error {
	if jsonMode && !listMode {
		return errors.New("--json requires --list")
	}
	if !listMode {
		return nil
	}
	for _, name := range listIncompatibleFlags {
		if flags.Changed(name) {
			return fmt.Errorf("--list cannot be combined with --%s", name)
		}
	}
	return nil
}

func resolveSingleDiscPath(path string) (string, error) {
	if strings.HasSuffix(strings.ToLower(path), ".iso") {
		return path, nil
	}

	var bdmvDirs []string
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && strings.EqualFold(d.Name(), "BDMV") {
			bdmvDirs = append(bdmvDirs, p)
			return filepath.SkipDir
		}
		return nil
	})
	if len(bdmvDirs) > 1 {
		return "", fmt.Errorf("--list requires a single Blu-ray folder or ISO path (found %d discs under %s)", len(bdmvDirs), path)
	}
	if len(bdmvDirs) == 1 {
		return path, nil
	}

	var isoFiles []string
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(strings.ToLower(p), ".iso") {
			isoFiles = append(isoFiles, p)
		}
		return nil
	})
	if len(isoFiles) > 1 {
		return "", fmt.Errorf("--list requires a single Blu-ray folder or ISO path (found %d ISO files under %s)", len(isoFiles), path)
	}
	if len(isoFiles) == 1 {
		return isoFiles[0], nil
	}
	return path, nil
}

func runList(ctx context.Context, path string, cfg settings.Settings, jsonOut bool, progress bool, out io.Writer, errOut io.Writer) error {
	target, err := resolveSingleDiscPath(path)
	if err != nil {
		return err
	}

	start := time.Now()
	var progressPrinter *scanProgressPrinter
	if progress {
		fmt.Fprintf(errOut, "Discovering playlists: %s\n", target)
		progressPrinter = newScanProgressPrinter(errOut)
	}

	result, err := bdinfo.DiscoverPlaylists(ctx, bdinfo.Options{
		Path:            target,
		Settings:        toLibrarySettings(cfg),
		IncludeTimeline: true,
		OnProgress: func(event bdinfo.ProgressEvent) {
			if !progress {
				return
			}
			switch event.Stage {
			case bdinfo.StageDiscovered:
				fmt.Fprintf(errOut, "Found %d playlists, %d clip infos, %d streams\n", event.Playlists, event.ClipInfos, event.Streams)
			case bdinfo.StageClipInfo, bdinfo.StagePlaylist, bdinfo.StageInitialize, bdinfo.StageScanComplete:
				if progressPrinter != nil {
					progressPrinter.Update(scanProgressFromEvent(event))
				}
			}
		},
	})
	if err != nil {
		return err
	}

	if progress {
		if progressPrinter != nil {
			progressPrinter.Finish()
		}
		fmt.Fprintf(errOut, "Discovery complete in %s\n", time.Since(start).Round(time.Millisecond))
	}

	preserveOrder := cfg.PlaylistOnly != "" || len(cfg.PlaylistsOnly) > 0
	view := buildListOutput(result, preserveOrder)
	if jsonOut {
		return writeListJSON(out, view)
	}
	return writeListText(out, view)
}

func buildListOutput(res bdinfo.Result, preserveOrder bool) listOutput {
	playlists := slices.Clone(res.Playlists)
	if !preserveOrder {
		sort.Slice(playlists, func(i, j int) bool {
			return playlists[i].Name < playlists[j].Name
		})
	}

	timelines := make(map[string]bdinfo.PlaylistTimeline, len(res.Timelines))
	for _, tl := range res.Timelines {
		timelines[tl.Name] = tl
	}

	out := listOutput{
		Disc: listDisc{
			Path:      res.Disc.Path,
			Title:     res.Disc.Title,
			Label:     res.Disc.Label,
			SizeBytes: res.Disc.SizeBytes,
			IsBDPlus:  res.Disc.IsBDPlus,
			IsBDJava:  res.Disc.IsBDJava,
			IsDBOX:    res.Disc.IsDBOX,
			IsPSP:     res.Disc.IsPSP,
			Is3D:      res.Disc.Is3D,
			Is50Hz:    res.Disc.Is50Hz,
			IsUHD:     res.Disc.IsUHD,
		},
		Playlists: make([]listPlaylist, 0, len(playlists)),
	}

	type clipStartKey struct {
		clipID string
		in45   uint32
	}

	for _, p := range playlists {
		clipIDs := make([]string, 0)
		clips := make([]listClip, 0)
		maxAngles := 0
		timelineLoop := false
		var tlOut listTimeline

		if tl, ok := timelines[p.Name]; ok {
			tlOut = listTimeline{
				Duration45: tl.Duration45,
				Complete:   tl.Complete,
			}
			if tl.Err != nil {
				tlOut.Error = tl.Err.Error()
			}
			seenStarts := make(map[clipStartKey]struct{}, len(tl.Items))
			for _, item := range tl.Items {
				angles := make([]listAngle, 0, len(item.Angles))
				for _, a := range item.Angles {
					la := listAngle{
						Index:          a.Index,
						ClipID:         a.Source.LogicalClip,
						SourcePath:     a.Source.Path,
						SourceKind:     a.Source.Kind,
						STCID:          a.STCID,
						DifferentAudio: a.DifferentAudio,
						Seamless:       a.Seamless,
					}
					if a.Err != nil {
						la.Error = a.Err.Error()
					}
					angles = append(angles, la)
				}
				if len(angles) > maxAngles {
					maxAngles = len(angles)
				}

				var clipID, sourcePath, sourceKind string
				if len(item.Angles) > 0 {
					clipID = item.Angles[0].Source.LogicalClip
					sourcePath = item.Angles[0].Source.Path
					sourceKind = item.Angles[0].Source.Kind
					if clipID != "" {
						clipIDs = append(clipIDs, clipID)
						key := clipStartKey{clipID: clipID, in45: item.In45}
						if _, dup := seenStarts[key]; dup {
							timelineLoop = true
						} else {
							seenStarts[key] = struct{}{}
						}
					}
				}

				lc := listClip{
					Index:               item.Index,
					ClipID:              clipID,
					SourcePath:          sourcePath,
					SourceKind:          sourceKind,
					In45:                item.In45,
					Out45:               item.Out45,
					Offset45:            item.Offset45,
					Duration45:          item.Duration45,
					ConnectionCondition: item.ConnectionCondition,
					AngleCount:          len(angles),
					Angles:              angles,
				}
				if item.Err != nil {
					lc.Error = item.Err.Error()
				}
				clips = append(clips, lc)
			}
		}

		out.Playlists = append(out.Playlists, listPlaylist{
			Name:              p.Name,
			LengthSeconds:     p.LengthSeconds,
			Length:            formatDurationHHMMSS(p.LengthSeconds),
			SizeBytes:         p.SizeBytes,
			TotalBitrateBps:   p.TotalBitrateBps,
			IsValid:           p.IsValid,
			HasHiddenTracks:   p.HasHiddenTracks,
			HasMultipleAngles: maxAngles > 1,
			AngleCount:        maxAngles,
			IsLoop:            p.HasLoops || timelineLoop,
			ClipIDs:           clipIDs,
			Clips:             clips,
			Timeline:          tlOut,
		})
	}

	if res.Scan.ScanError != "" || len(res.Scan.FileErrors) > 0 {
		scan := &listScan{ScanError: res.Scan.ScanError}
		if len(res.Scan.FileErrors) > 0 {
			scan.FileErrors = make(map[string]string, len(res.Scan.FileErrors))
			for k, v := range res.Scan.FileErrors {
				scan.FileErrors[k] = v
			}
		}
		out.Scan = scan
	}

	return out
}

func writeListJSON(w io.Writer, out listOutput) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func writeListText(w io.Writer, out listOutput) error {
	if out.Disc.Title != "" {
		if _, err := fmt.Fprintf(w, "Disc Title: %s\n", out.Disc.Title); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(w, "Disc Label: %s\n", out.Disc.Label); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Disc Size:  %s bytes\n\n", util.FormatNumber(int64(out.Disc.SizeBytes))); err != nil {
		return err
	}

	if len(out.Playlists) == 0 {
		if _, err := io.WriteString(w, "No playlists found.\n"); err != nil {
			return err
		}
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		if _, err := io.WriteString(tw, "PLAYLIST\tLENGTH\tSIZE\tBITRATE\tCLIPS\tANGLES\tVALID\tFLAGS\n"); err != nil {
			return err
		}
		for _, p := range out.Playlists {
			valid := "no"
			if p.IsValid {
				valid = "yes"
			}
			var flags []string
			if p.IsLoop {
				flags = append(flags, "loop")
			}
			if p.HasMultipleAngles {
				flags = append(flags, "multi-angle")
			}
			if p.HasHiddenTracks {
				flags = append(flags, "hidden")
			}
			flagText := "-"
			if len(flags) > 0 {
				flagText = strings.Join(flags, ",")
			}
			if _, err := fmt.Fprintf(tw, "%s\t%s\t%s bytes\t%s Mbps\t%d\t%d\t%s\t%s\n",
				p.Name,
				p.Length,
				util.FormatNumber(int64(p.SizeBytes)),
				formatListMbps(p.TotalBitrateBps),
				len(p.Clips),
				p.AngleCount,
				valid,
				flagText,
			); err != nil {
				return err
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}

	if out.Scan != nil {
		if _, err := io.WriteString(w, "\nWarnings:\n"); err != nil {
			return err
		}
		if out.Scan.ScanError != "" {
			if _, err := fmt.Fprintf(w, "  scan: %s\n", out.Scan.ScanError); err != nil {
				return err
			}
		}
		if len(out.Scan.FileErrors) > 0 {
			names := make([]string, 0, len(out.Scan.FileErrors))
			for name := range out.Scan.FileErrors {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				if _, err := fmt.Fprintf(w, "  %s: %s\n", name, out.Scan.FileErrors[name]); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func formatDurationHHMMSS(seconds float64) string {
	if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return "00:00:00"
	}
	ticks := max(int64(seconds*10000000.0), 0)
	totalSeconds := ticks / 10000000
	h := totalSeconds / 3600
	m := (totalSeconds % 3600) / 60
	s := totalSeconds % 60
	return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
}

func formatListMbps(bitrate uint64) string {
	if bitrate == 0 {
		return "0.00"
	}
	val := math.RoundToEven(float64(bitrate)/10000.0) / 100.0
	return fmt.Sprintf("%.2f", val)
}
