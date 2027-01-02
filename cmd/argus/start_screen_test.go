package main

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MunifTanjim/argus/internal/config"
	"github.com/MunifTanjim/argus/internal/node"
)

func TestLoadScreenSettingsReturnsLoaderResult(t *testing.T) {
	want := config.DefaultScreenConfig()
	want.Disabled = true
	load := func(string, config.ScreenConfig) (config.ScreenConfig, node.ScreenConfigErrors) {
		return want, node.ScreenConfigErrors{Keys: []string{"bad key"}}
	}
	cfg, errs := loadScreenSettings("init.lua", config.DefaultScreenConfig(), time.Second, load)
	if !reflect.DeepEqual(cfg, want) || !reflect.DeepEqual(errs, []string{"bad key"}) {
		t.Errorf("cfg = %+v, errs = %v", cfg, errs)
	}
}

// TestLoadScreenSettingsTimeout: a loader that stalls past the timer gives
// the defaults and one error.
func TestLoadScreenSettingsTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	load := func(string, config.ScreenConfig) (config.ScreenConfig, node.ScreenConfigErrors) {
		<-release
		return config.ScreenConfig{Disabled: true}, node.ScreenConfigErrors{}
	}
	cfg, errs := loadScreenSettings("init.lua", config.DefaultScreenConfig(), 20*time.Millisecond, load)
	if !reflect.DeepEqual(cfg, config.DefaultScreenConfig()) {
		t.Errorf("cfg = %+v, want the defaults", cfg)
	}
	if len(errs) != 1 || !strings.Contains(errs[0], "took longer than 20ms") {
		t.Errorf("errs = %v", errs)
	}
}
