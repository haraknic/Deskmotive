package main

import (
	"testing"

	"github.com/haraknic/Deskmotive/internal/capture"
)

func TestParseFlagsDefaults(t *testing.T) {
	o, err := parseFlags(nil)
	if err != nil {
		t.Fatal(err)
	}
	if o.port != 7777 || o.fps != 60 || o.quality != 80 || o.display != -1 || o.codec != "auto" {
		t.Fatalf("unexpected defaults %+v", o)
	}
}

func TestParseFlagsValidation(t *testing.T) {
	bad := [][]string{
		{"--port", "0"},
		{"--port", "70000"},
		{"--fps", "1"},
		{"--fps", "1000"},
		{"--quality", "5"},
		{"--code", "12ab"},
		{"--code", "12"},
		{"--advertise", "http://x"},
		{"--mode", "turbo"},
		{"--game-fps", "10"},
		{"--game-bitrate", "1"},
		{"--advertise", "1.2.3.4:80"},
		{"--nope"},
	}
	for _, args := range bad {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("parseFlags(%v) accepted invalid input", args)
		}
	}
	o, err := parseFlags([]string{"--port", "9000", "--fps", "144", "--code", "2468", "--no-auth", "--demo"})
	if err != nil {
		t.Fatal(err)
	}
	if o.port != 9000 || o.fps != 144 || o.code != "2468" || !o.noAuth || !o.demo {
		t.Fatalf("flags not applied: %+v", o)
	}
}

func TestDefaultDisplayPrefersSecondary(t *testing.T) {
	ds := []capture.Display{{Index: 0, Primary: true}, {Index: 1}, {Index: 2}}
	if got := defaultDisplay(ds); got != 1 {
		t.Fatalf("got %d, want 1", got)
	}
	if got := defaultDisplay(ds[:1]); got != 0 {
		t.Fatalf("single display: got %d, want 0", got)
	}
}

func TestSpaced(t *testing.T) {
	if spaced("123456") != "123 456" || spaced("1234") != "1234" {
		t.Fatal("spaced formatting wrong")
	}
}
