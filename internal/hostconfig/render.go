package hostconfig

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Render composes a hub candidate without changing the installed configuration.
func Render(base, push, account string) ([]byte, Config, error) {
	data, err := os.ReadFile(base)
	if err != nil {
		return nil, Config{}, err
	}
	if _, err := Parse(data); err != nil {
		return nil, Config{}, err
	}
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, Config{}, err
	}
	mapping := document.Content[0]
	if account != "" {
		info, err := os.Lstat(account)
		if err != nil || !info.Mode().IsRegular() {
			return nil, Config{}, errors.New("agy fleet account must be a regular file")
		}
		address, err := os.ReadFile(account)
		if err != nil {
			return nil, Config{}, errors.New("agy fleet account could not be read")
		}
		item := Profile{Name: "antigravity-personal", Label: "Antigravity · Personal", Command: "agy", Provider: "antigravity", Home: "~/.gemini", AccountEmail: strings.TrimSuffix(string(address), "\n")}
		var row yaml.Node
		if err := row.Encode(item); err != nil {
			return nil, Config{}, err
		}
		var profiles *yaml.Node
		for i := 0; i < len(mapping.Content); i += 2 {
			if mapping.Content[i].Value == "profiles" {
				profiles = mapping.Content[i+1]
				break
			}
		}
		if profiles == nil || profiles.Kind != yaml.SequenceNode {
			return nil, Config{}, errors.New("publishing agy requires a profiles sequence in the base yaml")
		}
		profiles.Content = append(profiles.Content, &row)
	}
	if push != "" {
		data, err := os.ReadFile(push)
		if err != nil {
			return nil, Config{}, err
		}
		// Parse the fragment with the same single-document and strict field rules.
		fragment, err := Parse(append([]byte("version: 1\nprofiles: []\n"), data...))
		if err != nil {
			return nil, Config{}, fmt.Errorf("android push: %w", err)
		}
		var node yaml.Node
		if err := yaml.Unmarshal(data, &node); err != nil {
			return nil, Config{}, err
		}
		if fragment.AndroidPush == nil || len(node.Content) != 1 || node.Content[0].Kind != yaml.MappingNode ||
			len(node.Content[0].Content) != 2 || node.Content[0].Content[0].Value != "android_push" {
			return nil, Config{}, errors.New("android push file requires exactly the android_push key")
		}
		mapping.Content = append(mapping.Content, node.Content[0].Content...)
	}
	data, err = yaml.Marshal(&document)
	if err != nil {
		return nil, Config{}, err
	}
	config, err := Parse(data)
	if err != nil {
		return nil, Config{}, err
	}
	return data, config, nil
}
