package roscope

import (
	"bytes"
	_ "embed"
	"fmt"

	"go.yaml.in/yaml/v3"
)

//go:embed starter.yaml
var starter []byte

// Setup is an explicit inventory and selection for the first-run wizard.
type Setup struct {
	Theme                       string
	TUIDefault                  bool
	LogDir                      string
	Files                       []FileSpec
	Inputs                      []InputSpec
	Routers                     []RouterSpec
	FlagIntegrity, GroupRepeats bool
}

// YAML creates a self-contained policy without installing or activating it.
func (s Setup) YAML() ([]byte, error) {
	var base yaml.Node
	if err := yaml.Unmarshal(starter, &base); err != nil {
		return nil, err
	}
	doc := base.Content[0]
	for i := 0; i < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "rules" {
			continue
		}
		seq := doc.Content[i+1]
		selected := seq.Content[:0]
		for _, node := range seq.Content {
			var rule struct{ ID string }
			if err := node.Decode(&rule); err != nil {
				return nil, err
			}
			if rule.ID == "integrity" && !s.FlagIntegrity || rule.ID == "repeats" && !s.GroupRepeats {
				continue
			}
			selected = append(selected, node)
		}
		seq.Content = selected
	}
	type tuiBlock struct {
		Default bool `yaml:"default"`
	}
	var tuiCfg *tuiBlock
	if s.TUIDefault {
		tuiCfg = &tuiBlock{Default: true}
	}
	var themeVal string
	if s.Theme != "" && s.Theme != "default" {
		themeVal = s.Theme
	}
	var inventory yaml.Node
	if err := inventory.Encode(struct {
		Theme   string       `yaml:"theme,omitempty"`
		TUI     *tuiBlock    `yaml:"tui,omitempty"`
		LogDir  string       `yaml:"log_dir,omitempty"`
		Files   []FileSpec   `yaml:"files,omitempty"`
		Inputs  []InputSpec  `yaml:"inputs,omitempty"`
		Routers []RouterSpec `yaml:"routers,omitempty"`
	}{themeVal, tuiCfg, s.LogDir, s.Files, s.Inputs, s.Routers}); err != nil {
		return nil, err
	}
	doc.Content = append(doc.Content, inventory.Content...)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	if _, err := ParseConfig(buf.Bytes()); err != nil {
		return nil, fmt.Errorf("setup: %w", err)
	}
	return buf.Bytes(), nil
}
