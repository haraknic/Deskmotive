package video

import (
	"slices"
	"strings"
	"testing"
)

func ids(es []Encoder) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

func TestAutoOrderPrefersX264OnBigCPUs(t *testing.T) {
	all := []Encoder{{ID: "amf"}, {ID: "nvenc"}, {ID: "x264"}, {ID: "mf"}}
	if got := ids(autoOrder(all, 12)); !slices.Equal(got, []string{"x264", "amf", "nvenc", "mf"}) {
		t.Fatalf("12 threads: %v", got)
	}
	if got := ids(autoOrder(all, 4)); !slices.Equal(got, []string{"amf", "nvenc", "x264", "mf"}) {
		t.Fatalf("4 threads: %v", got)
	}
}

func TestPick(t *testing.T) {
	all := Encoders()
	if got := Pick(all, "x264"); len(got) != 1 || got[0].ID != "x264" {
		t.Fatalf("Pick x264 = %v", ids(got))
	}
	if got := Pick(all, "nope"); got != nil {
		t.Fatalf("unknown encoder should give nil, got %v", ids(got))
	}
	for _, e := range Pick(all, AutoHardware) {
		if e.ID == "x264" {
			t.Fatal("auto-hardware must not include x264")
		}
	}
	if got := Pick(all, "auto"); len(got) != len(all) {
		t.Fatalf("auto should try every encoder, got %v", ids(got))
	}
}

func TestEncoderArgsAreLowLatency(t *testing.T) {
	spec := Spec{Width: 1920, Height: 1080, FPS: 120, BitrateKbps: 30000}
	for _, e := range Encoders() {
		args := strings.Join(e.Args(spec), " ")
		for _, want := range []string{"-bf 0", "-b:v 30000k", "-g 240"} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: missing %q in %s", e.ID, want, args)
			}
		}
	}
	amf := strings.Join(amfEncoder(spec), " ")
	for _, want := range []string{"-async_depth 1", "-latency 1", "-preanalysis 0", "constrained_baseline"} {
		if !strings.Contains(amf, want) {
			t.Errorf("amf args missing %q", want)
		}
	}
	in := strings.Join(InputArgs(spec), " ")
	if !strings.Contains(in, "-pix_fmt nv12") || !strings.Contains(in, "1920x1080") || !strings.Contains(in, "-color_range tv") {
		t.Errorf("input args: %s", in)
	}
	out := strings.Join(OutputArgs(5004), " ")
	for _, want := range []string{"-fps_mode passthrough", "dump_extra", "-flush_packets 1", "rtp://127.0.0.1:5004"} {
		if !strings.Contains(out, want) {
			t.Errorf("output args missing %q", want)
		}
	}
}

func TestFindFFmpegExplicitMissing(t *testing.T) {
	if _, err := FindFFmpeg(`Z:\definitely\not\here\ffmpeg.exe`); err == nil {
		t.Fatal("a missing explicit path should be an error")
	}
}
