package scaffold

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// MetadataFile is written at the generated project root for future upgrade
// tooling. It records the framework and template versions without adding any
// upgrade command in this version.
const MetadataFile = ".axon.json"

// TemplateName and TemplateVersion identify the embedded skeleton generation.
const (
	TemplateName           = "default"
	TemplateVersion        = "1"
	MinimalTemplateName    = "minimal"
	MinimalTemplateVersion = "1"
)

// ProjectMetadata is persisted in MetadataFile. SchemaVersion is bumped only
// for incompatible metadata layout changes.
type ProjectMetadata struct {
	SchemaVersion    int    `json:"schema_version"`
	FrameworkVersion string `json:"framework_version"`
	Template         string `json:"template"`
	TemplateVersion  string `json:"template_version"`
	Module           string `json:"module"`
	AppName          string `json:"app_name,omitempty"`
}

// ReadMetadata loads and decodes the generated project's MetadataFile.
func ReadMetadata(dir string) (*ProjectMetadata, error) {
	b, err := os.ReadFile(filepath.Join(dir, MetadataFile))
	if err != nil {
		return nil, err
	}
	var meta ProjectMetadata
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil, fmt.Errorf("scaffold: decode %s: %w", MetadataFile, err)
	}
	return &meta, nil
}

func writeProjectMetadata(dir string, meta ProjectMetadata) error {
	b, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return atomicWrite(filepath.Join(dir, MetadataFile), b, 0o644)
}
