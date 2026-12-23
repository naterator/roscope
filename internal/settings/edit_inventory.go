package settings

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/naterator/roscope/pkg/roscope"
	"go.yaml.in/yaml/v3"
)

const defaultSyslogHeader = `^(?P<timestamp>\S+)(?:\s+received=(?P<received>\S+))?\s+source=(?P<source_ip>\S+)\s+host=(?P<reported_host>\S+)\s+tag=(?P<topics>\S+)(?:\s+(?P<message>.*))?$`

// InventoryUpdate describes a non-destructive surgical update to a ROScope
// YAML configuration file's inventory (log_dir, inputs, files, routers) and
// optionally top-level UI/telemetry preferences.
type InventoryUpdate struct {
	LogDir          string
	Inputs          []roscope.InputSpec
	Files           []roscope.FileSpec
	Routers         []roscope.RouterSpec
	UpdatePrefs     bool
	Theme           string
	Color           string
	TUIDefault      bool
	MetricsInterval string
}

// PreviewInventoryYAML applies upd to orig YAML bytes using yaml.Node AST
// editing so existing comments, rules, levels, redactions, and custom sections
// remain intact, and validates the output with roscope.ParseConfig.
func PreviewInventoryYAML(orig []byte, upd InventoryUpdate) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(orig, &doc); err != nil {
		return nil, fmt.Errorf("%w: parse YAML: %v", roscope.ErrInvalidOption, err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: configuration root must be a YAML mapping", roscope.ErrInvalidOption)
	}
	root := doc.Content[0]

	// Guard against YAML aliases on inventory keys.
	for _, k := range []string{"log_dir", "inputs", "files", "routers"} {
		if n := findMapValue(root, k); n != nil && (n.Kind == yaml.AliasNode || n.Anchor != "") {
			return nil, fmt.Errorf("%w: %q uses YAML anchors/aliases; edit safely with 'roscope config edit'", roscope.ErrInvalidOption, k)
		}
	}

	// log_dir
	logDir := strings.TrimSpace(upd.LogDir)
	if logDir == "" {
		deleteMapKey(root, "log_dir")
	} else {
		setMapScalar(root, "log_dir", "!!str", logDir)
	}

	// Ensure header exists if syslog/auto file inputs or legacy files are present.
	needsHeader := len(upd.Files) > 0
	for _, in := range upd.Inputs {
		if in.Type == "" || in.Type == roscope.InputFile {
			if in.Format == "" || in.Format == roscope.FormatSyslog || in.Format == roscope.FormatAuto {
				needsHeader = true
				break
			}
		}
	}
	if needsHeader && findMapValue(root, "header") == nil {
		setMapScalar(root, "header", "!!str", defaultSyslogHeader)
	}

	// files
	if err := setOrDeleteYAMLNode(root, "files", upd.Files, len(upd.Files) == 0); err != nil {
		return nil, err
	}
	// inputs
	if err := setOrDeleteYAMLNode(root, "inputs", upd.Inputs, len(upd.Inputs) == 0); err != nil {
		return nil, err
	}
	// routers
	if err := setOrDeleteYAMLNode(root, "routers", upd.Routers, len(upd.Routers) == 0); err != nil {
		return nil, err
	}

	// Optional preferences update.
	if upd.UpdatePrefs {
		themeVal := strings.TrimSpace(upd.Theme)
		if themeVal == "" || themeVal == "default" {
			deleteMapKey(root, "theme")
		} else {
			if existing := findMapValue(root, "theme"); existing != nil {
				existing.Kind = yaml.ScalarNode
				existing.Tag = "!!str"
				existing.Value = themeVal
			} else {
				insertTopPreference(root, "theme", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: themeVal})
			}
		}

		colorVal := strings.TrimSpace(upd.Color)
		if colorVal == "" || colorVal == "auto" {
			deleteMapKey(root, "color")
		} else {
			if existing := findMapValue(root, "color"); existing != nil {
				existing.Kind = yaml.ScalarNode
				existing.Tag = "!!str"
				existing.Value = colorVal
			} else {
				insertTopPreference(root, "color", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: colorVal})
			}
		}

		metricsVal := strings.ToLower(strings.TrimSpace(upd.MetricsInterval))
		if metricsVal == "" || metricsVal == "2s" {
			deleteMapKey(root, "metrics_interval")
		} else {
			if existing := findMapValue(root, "metrics_interval"); existing != nil {
				existing.Kind = yaml.ScalarNode
				existing.Tag = "!!str"
				existing.Value = metricsVal
			} else {
				insertTopPreference(root, "metrics_interval", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: metricsVal})
			}
		}

		tuiNode := findMapValue(root, "tui")
		if upd.TUIDefault {
			if tuiNode == nil {
				tuiNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
				insertTopPreference(root, "tui", tuiNode)
			}
			if tuiNode.Kind == yaml.MappingNode {
				setMapScalar(tuiNode, "default", "!!bool", "true")
			}
		} else if tuiNode != nil && tuiNode.Kind == yaml.MappingNode {
			deleteMapKey(tuiNode, "default")
			if len(tuiNode.Content) == 0 {
				deleteMapKey(root, "tui")
			}
		}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if _, err := roscope.ParseConfig(out); err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}
	return out, nil
}

// ApplyInventory atomically updates the YAML configuration file at path with
// upd while preserving comments and untouched policy sections.
func ApplyInventory(ctx context.Context, path string, upd InventoryUpdate, overrides []Override) (Snapshot, error) {
	target, err := resolveSymlinkTarget(path)
	if err != nil {
		return Snapshot{}, err
	}
	err = withFileLock(ctx, target, func() error {
		orig, rerr := os.ReadFile(target)
		if rerr != nil {
			return rerr
		}
		updated, perr := PreviewInventoryYAML(orig, upd)
		if perr != nil {
			return perr
		}
		return atomicWritePrivate(target, updated)
	})
	if err != nil {
		return Snapshot{}, err
	}
	return Inspect(path, overrides)
}

func setOrDeleteYAMLNode(root *yaml.Node, key string, value any, empty bool) error {
	if empty {
		deleteMapKey(root, key)
		return nil
	}
	var encoded yaml.Node
	if err := encoded.Encode(value); err != nil {
		return err
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == key {
			// Preserve any head/line comment attached to the key or value node.
			encoded.HeadComment = root.Content[i+1].HeadComment
			root.Content[i+1] = &encoded
			return nil
		}
	}
	root.Content = append(root.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&encoded,
	)
	return nil
}
