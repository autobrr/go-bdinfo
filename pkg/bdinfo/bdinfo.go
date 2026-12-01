// Copyright (c) 2026, s0up and the autobrr contributors.
// SPDX-License-Identifier: GPL-2.0-or-later

package bdinfo

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/autobrr/go-bdinfo/internal/bdrom"
	"github.com/autobrr/go-bdinfo/internal/report"
	internalsettings "github.com/autobrr/go-bdinfo/internal/settings"
	"github.com/autobrr/go-bdinfo/pkg/bdinfo/video"
)

// Stage represents a coarse progress stage for Run.
type Stage string

const (
	StageStarting        Stage = "starting"
	StageDiscovered      Stage = "discovered"
	StageScanning        Stage = "scanning"
	StageClipInfo        Stage = "clipinfo"
	StagePlaylist        Stage = "playlist"
	StageStream          Stage = "stream"
	StageInitialize      Stage = "initialize"
	StageScanComplete    Stage = "scan_complete"
	StageRenderingReport Stage = "rendering_report"
	StageDone            Stage = "done"
)

// ProgressEvent is emitted when Run transitions between major phases.
type ProgressEvent struct {
	Stage          Stage
	Path           string
	Playlists      int
	ClipInfos      int
	Streams        int
	Completed      int
	Total          int
	TotalBytes     uint64
	ProcessedBytes uint64
	Elapsed        time.Duration
	OccurredAt     time.Time
}

// Settings are library-facing scan and report controls.
type Settings struct {
	GenerateStreamDiagnostics bool
	ExtendedStreamDiagnostics bool
	EnableSSIF                bool
	BigPlaylistOnly           bool
	FilterLoopingPlaylists    bool
	FilterShortPlaylists      bool
	FilterShortPlaylistsVal   int
	KeepStreamOrder           bool
	GenerateTextSummary       bool
	ReportFileName            string
	IncludeVersionAndNotes    bool
	GroupByTime               bool
	ForumsOnly                bool
	PlaylistOnly              string
	// PlaylistsOnly restricts discovery and scanning to the selected playlists.
	// Entries are normalized to XXXXX.MPLS and deduplicated while preserving order.
	// When both PlaylistOnly and PlaylistsOnly are set, their selections are combined.
	PlaylistsOnly    []string
	MainPlaylistOnly bool
	SummaryOnly      bool
}

// DefaultSettings returns library defaults equivalent to CLI defaults.
func DefaultSettings(reportBaseDir string) Settings {
	base := internalsettings.Default(reportBaseDir)
	return fromInternalSettings(base)
}

// Options configure one Run call for a single disc folder or ISO path.
type Options struct {
	// VideoConsumer optionally collects complete video ES during the existing scan.
	// A nonnil factory implies IncludeTimeline. Discovery never calls the factory.
	VideoConsumer video.Factory
	// IncludeTimeline retains exact MPLS/CLPI facts. The default avoids detail allocations.
	IncludeTimeline bool
	Path            string
	ReportPath      string
	Settings        Settings
	OnProgress      func(ProgressEvent)
}

// DiscInfo contains high-level disc metadata.
type DiscInfo struct {
	Path      string
	Title     string
	Label     string
	SizeBytes uint64
	IsBDPlus  bool
	IsBDJava  bool
	IsDBOX    bool
	IsPSP     bool
	Is3D      bool
	Is50Hz    bool
	IsUHD     bool
}

// PlaylistInfo contains top-level playlist metrics.
type PlaylistInfo struct {
	Name            string
	LengthSeconds   float64
	SizeBytes       uint64
	TotalBitrateBps uint64
	HasHiddenTracks bool
	HasLoops        bool
	IsValid         bool
}

// ScanInfo exposes non-fatal scan errors captured during Run.
type ScanInfo struct {
	ScanError  string
	FileErrors map[string]string
}

// Result contains structured scan output plus rendered report content.
type Result struct {
	// Timelines describes playlists contributing to Run's selected report.
	// Discovery returns timelines for every discovered playlist, or the explicit
	// PlaylistOnly/PlaylistsOnly selection, independently of report filters. This is not HDR extraction.
	Timelines []PlaylistTimeline
	// Collection records factory decisions and transport outcomes separately from
	// report generation. Discovery leaves it nil. Callback failures are nonfatal to Run.
	Collection []video.StreamResult
	Disc       DiscInfo
	Playlists  []PlaylistInfo
	Scan       ScanInfo
	// Report is the text the CLI writes for the same settings: the full report,
	// or one block when SummaryOnly or ForumsOnly is set.
	Report string
	// QuickSummary is the QUICK SUMMARY block, byte-identical to the CLI
	// --summaryonly output. Empty when GenerateTextSummary is off.
	QuickSummary string
	// ForumsBlock is the BEGIN FORUMS PASTE ... END FORUMS PASTE block(s),
	// byte-identical to the CLI --forumsonly output. Like the CLI, it falls
	// back to the full report when no playlist was reported.
	ForumsBlock string
	ReportPath  string
}

// DiscoverPlaylists opens the disc and returns playlist metadata without scanning stream files.
// Faster than Run for discovery: scans CLPI and MPLS only, skips the expensive M2TS read.
// The returned Result has Disc and Playlists populated; Report, QuickSummary and ForumsBlock are always empty.
// Requested timelines follow Playlists; main/biggest and summary settings do not narrow discovery.
func DiscoverPlaylists(ctx context.Context, options Options) (Result, error) {
	if options.Path == "" {
		return Result{}, errors.New("path is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	start := time.Now()
	emit(options.OnProgress, ProgressEvent{
		Stage:      StageStarting,
		Path:       options.Path,
		OccurredAt: time.Now(),
	})

	cfg := toInternalSettings(options.Settings)
	rom, err := bdrom.New(options.Path, cfg)
	if err != nil {
		return Result{}, err
	}
	defer rom.Close()
	rom.CaptureTimeline = options.IncludeTimeline || options.VideoConsumer != nil

	if err := filterROMToPlaylists(rom, cfg.PlaylistOnly, cfg.PlaylistsOnly); err != nil {
		return Result{}, err
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageDiscovered,
		Path:       options.Path,
		Playlists:  len(rom.PlaylistFiles),
		ClipInfos:  len(rom.StreamClipFiles),
		Streams:    len(rom.StreamFiles),
		OccurredAt: time.Now(),
	})

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageScanning,
		Path:       options.Path,
		OccurredAt: time.Now(),
	})
	scan := rom.ScanMetadataWithProgress(ctx, scanProgressFunc(options))
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageScanComplete,
		Path:       options.Path,
		Completed:  1,
		Total:      1,
		Elapsed:    time.Since(start),
		OccurredAt: time.Now(),
	})

	playlists := orderedPlaylists(rom)
	result := Result{
		Disc:      buildDiscInfo(rom),
		Playlists: buildPlaylistInfo(playlists, true),
		Scan:      buildScanInfo(scan),
	}
	if rom.CaptureTimeline {
		result.Timelines = buildTimelines(playlists, rom.StreamFiles, false)
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageDone,
		Path:       options.Path,
		Elapsed:    time.Since(start),
		OccurredAt: time.Now(),
	})

	return result, nil
}

// Run scans one path and returns structured output plus report content.
// The API does not write files; callers own output persistence behavior.
func Run(ctx context.Context, options Options) (Result, error) {
	if options.Path == "" {
		return Result{}, errors.New("path is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	start := time.Now()
	emit(options.OnProgress, ProgressEvent{
		Stage:      StageStarting,
		Path:       options.Path,
		OccurredAt: time.Now(),
	})

	cfg := toInternalSettings(options.Settings)
	rom, err := bdrom.New(options.Path, cfg)
	if err != nil {
		return Result{}, err
	}
	defer rom.Close()
	rom.CaptureTimeline = options.IncludeTimeline || options.VideoConsumer != nil
	rom.VideoConsumer = options.VideoConsumer

	if err := filterROMToPlaylists(rom, cfg.PlaylistOnly, cfg.PlaylistsOnly); err != nil {
		return Result{}, err
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageDiscovered,
		Path:       options.Path,
		Playlists:  len(rom.PlaylistFiles),
		ClipInfos:  len(rom.StreamClipFiles),
		Streams:    len(rom.StreamFiles),
		OccurredAt: time.Now(),
	})

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageScanning,
		Path:       options.Path,
		OccurredAt: time.Now(),
	})
	scan := rom.ScanWithProgress(ctx, scanProgressFunc(options))
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageScanComplete,
		Path:       options.Path,
		Completed:  1,
		Total:      1,
		Elapsed:    time.Since(start),
		OccurredAt: time.Now(),
	})

	playlists := orderedPlaylists(rom)
	emit(options.OnProgress, ProgressEvent{
		Stage:      StageRenderingReport,
		Path:       options.Path,
		OccurredAt: time.Now(),
	})

	reportPath, rendered, err := report.RenderReport(options.ReportPath, rom, playlists, scan, cfg)
	if err != nil {
		return Result{}, err
	}

	result := Result{
		Disc:         buildDiscInfo(rom),
		Playlists:    buildPlaylistInfo(playlists, false),
		Scan:         buildScanInfo(scan),
		Report:       rendered.Report,
		QuickSummary: rendered.QuickSummary,
		ForumsBlock:  rendered.ForumsBlock,
		ReportPath:   reportPath,
	}
	if rom.CaptureTimeline {
		result.Timelines = buildTimelines(rendered.Playlists, rom.StreamFiles, true)
	}
	if options.VideoConsumer != nil {
		for _, name := range slices.Sorted(maps.Keys(rom.StreamFiles)) {
			result.Collection = append(result.Collection, rom.StreamFiles[name].Collection...)
		}
	}

	emit(options.OnProgress, ProgressEvent{
		Stage:      StageDone,
		Path:       options.Path,
		Elapsed:    time.Since(start),
		OccurredAt: time.Now(),
	})

	return result, nil
}

func emit(cb func(ProgressEvent), event ProgressEvent) {
	if cb != nil {
		cb(event)
	}
}

// scanProgressFunc forwards bdrom scan progress to options.OnProgress, or
// returns nil when the caller did not ask for progress.
func scanProgressFunc(options Options) bdrom.ScanProgressFunc {
	if options.OnProgress == nil {
		return nil
	}
	return func(update bdrom.ScanProgress) {
		stage, ok := stageFromScanProgress(update.Stage)
		if !ok {
			return
		}
		emit(options.OnProgress, ProgressEvent{
			Stage:          stage,
			Path:           options.Path,
			Completed:      update.Completed,
			Total:          update.Total,
			ProcessedBytes: update.ProcessedBytes,
			TotalBytes:     update.TotalBytes,
			OccurredAt:     time.Now(),
		})
	}
}

func stageFromScanProgress(stage bdrom.ScanProgressStage) (Stage, bool) {
	switch stage {
	case bdrom.ScanStageClipInfo:
		return StageClipInfo, true
	case bdrom.ScanStagePlaylist:
		return StagePlaylist, true
	case bdrom.ScanStageStream:
		return StageStream, true
	case bdrom.ScanStageInitialize:
		return StageInitialize, true
	default:
		return "", false
	}
}

func orderedPlaylists(rom *bdrom.BDROM) []*bdrom.PlaylistFile {
	playlists := make([]*bdrom.PlaylistFile, 0, len(rom.PlaylistFiles))
	if len(rom.PlaylistOrder) > 0 {
		for _, name := range rom.PlaylistOrder {
			if pl, ok := rom.PlaylistFiles[name]; ok {
				playlists = append(playlists, pl)
			}
		}
		return playlists
	}
	for _, pl := range rom.PlaylistFiles {
		playlists = append(playlists, pl)
	}
	return playlists
}

func buildDiscInfo(rom *bdrom.BDROM) DiscInfo {
	return DiscInfo{
		Path:      rom.Path,
		Title:     rom.DiscTitle,
		Label:     rom.VolumeLabel,
		SizeBytes: rom.Size,
		IsBDPlus:  rom.IsBDPlus,
		IsBDJava:  rom.IsBDJava,
		IsDBOX:    rom.IsDBOX,
		IsPSP:     rom.IsPSP,
		Is3D:      rom.Is3D,
		Is50Hz:    rom.Is50Hz,
		IsUHD:     rom.IsUHD,
	}
}

func buildPlaylistInfo(playlists []*bdrom.PlaylistFile, metadataOnly bool) []PlaylistInfo {
	out := make([]PlaylistInfo, 0, len(playlists))
	for _, playlist := range playlists {
		if playlist == nil {
			continue
		}
		sizeBytes := playlist.TotalSize()
		if sizeBytes == 0 && metadataOnly {
			sizeBytes = playlist.MainAngleFileSize()
		}
		var totalBitrateBps uint64
		if length := playlist.TotalLength(); length > 0 {
			totalBitrateBps = uint64(float64(sizeBytes) * 8.0 / length)
		}
		out = append(out, PlaylistInfo{
			Name:            playlist.Name,
			LengthSeconds:   playlist.TotalLength(),
			SizeBytes:       sizeBytes,
			TotalBitrateBps: totalBitrateBps,
			HasHiddenTracks: playlist.HasHiddenTracks,
			HasLoops:        playlist.HasLoops,
			IsValid:         playlist.IsValid(),
		})
	}
	return out
}

func buildScanInfo(scan bdrom.ScanResult) ScanInfo {
	info := ScanInfo{FileErrors: make(map[string]string, len(scan.FileErrors))}
	if scan.ScanError != nil {
		info.ScanError = scan.ScanError.Error()
	}
	for name, err := range scan.FileErrors {
		if err == nil {
			continue
		}
		info.FileErrors[name] = err.Error()
	}
	return info
}

func fromInternalSettings(s internalsettings.Settings) Settings {
	return Settings{
		GenerateStreamDiagnostics: s.GenerateStreamDiagnostics,
		ExtendedStreamDiagnostics: s.ExtendedStreamDiagnostics,
		EnableSSIF:                s.EnableSSIF,
		BigPlaylistOnly:           s.BigPlaylistOnly,
		FilterLoopingPlaylists:    s.FilterLoopingPlaylists,
		FilterShortPlaylists:      s.FilterShortPlaylists,
		FilterShortPlaylistsVal:   s.FilterShortPlaylistsVal,
		KeepStreamOrder:           s.KeepStreamOrder,
		GenerateTextSummary:       s.GenerateTextSummary,
		ReportFileName:            s.ReportFileName,
		IncludeVersionAndNotes:    s.IncludeVersionAndNotes,
		GroupByTime:               s.GroupByTime,
		ForumsOnly:                s.ForumsOnly,
		PlaylistOnly:              s.PlaylistOnly,
		PlaylistsOnly:             slices.Clone(s.PlaylistsOnly),
		MainPlaylistOnly:          s.MainPlaylistOnly,
		SummaryOnly:               s.SummaryOnly,
	}
}

func toInternalSettings(s Settings) internalsettings.Settings {
	return internalsettings.Settings{
		GenerateStreamDiagnostics: s.GenerateStreamDiagnostics,
		ExtendedStreamDiagnostics: s.ExtendedStreamDiagnostics,
		EnableSSIF:                s.EnableSSIF,
		BigPlaylistOnly:           s.BigPlaylistOnly,
		FilterLoopingPlaylists:    s.FilterLoopingPlaylists,
		FilterShortPlaylists:      s.FilterShortPlaylists,
		FilterShortPlaylistsVal:   s.FilterShortPlaylistsVal,
		KeepStreamOrder:           s.KeepStreamOrder,
		GenerateTextSummary:       s.GenerateTextSummary,
		ReportFileName:            s.ReportFileName,
		IncludeVersionAndNotes:    s.IncludeVersionAndNotes,
		GroupByTime:               s.GroupByTime,
		ForumsOnly:                s.ForumsOnly,
		PlaylistOnly:              s.PlaylistOnly,
		PlaylistsOnly:             slices.Clone(s.PlaylistsOnly),
		MainPlaylistOnly:          s.MainPlaylistOnly,
		SummaryOnly:               s.SummaryOnly,
	}
}

func normalizePlaylistName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	base := filepath.Base(trimmed)
	normalized := strings.ToUpper(base)
	if filepath.Ext(normalized) == "" {
		normalized += ".MPLS"
	}
	return normalized
}

func normalizePlaylistSelection(playlistOnly string, playlistsOnly []string) []string {
	raw := make([]string, 0, len(playlistsOnly)+1)
	if playlistOnly != "" {
		raw = append(raw, playlistOnly)
	}
	raw = append(raw, playlistsOnly...)

	seen := make(map[string]struct{}, len(raw))
	selected := make([]string, 0, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			normalized := normalizePlaylistName(part)
			if normalized == "" {
				continue
			}
			if _, ok := seen[normalized]; ok {
				continue
			}
			seen[normalized] = struct{}{}
			selected = append(selected, normalized)
		}
	}
	return selected
}

func filterROMToPlaylists(rom *bdrom.BDROM, playlistOnly string, playlistsOnly []string) error {
	if rom == nil {
		return nil
	}
	selected := normalizePlaylistSelection(playlistOnly, playlistsOnly)
	if len(selected) == 0 {
		if playlistOnly != "" || len(playlistsOnly) > 0 {
			return errors.New("playlist selection contains no playlist names")
		}
		return nil
	}

	filtered := make(map[string]*bdrom.PlaylistFile, len(selected))
	var missing []string
	for _, name := range selected {
		pl, ok := rom.PlaylistFiles[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		filtered[name] = pl
	}
	if len(missing) == 1 {
		return fmt.Errorf("playlist not found: %s", missing[0])
	}
	if len(missing) > 1 {
		return fmt.Errorf("playlists not found: %s", strings.Join(missing, ", "))
	}

	rom.PlaylistFiles = filtered
	rom.PlaylistOrder = selected
	return nil
}
