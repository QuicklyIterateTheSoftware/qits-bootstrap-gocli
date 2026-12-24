package graph

import (
	"fmt"
	"strings"
)

// ReleasePath is where .config/qits/release.yml is, repository-relative — the artifacts: a
// repository's release publishes.
const ReleasePath = ".config/qits/release.yml"

// DeploymentsPath is where .config/qits/deployments.yml is, repository-relative — what a
// repository deploys as.
const DeploymentsPath = ".config/qits/deployments.yml"

// ReleaseArtifacts reads artifacts: of .config/qits/release.yml: every declared artifact, in file
// order; empty for an empty file or one with no artifacts:.
//
// Only the coordinates are read: type, name and the optional path. Every other key (sbom, link,
// publish, the archetype, the slots) is the release recipe's and is passed by.
//
// It is an error when the file is not YAML, artifacts: is not a list, or an entry is not a
// mapping carrying a type and a name.
func ReleaseArtifacts(releaseYml string) ([]DeclaredArtifact, error) {
	top, err := YamlMapping(ReleasePath, releaseYml)
	if err != nil {
		return nil, err
	}
	artifacts, present := top["artifacts"]
	if !present || artifacts == nil {
		return nil, nil
	}
	entries, ok := artifacts.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: artifacts must be a list, not %s", ReleasePath, yamlKind(artifacts))
	}
	var declared []DeclaredArtifact
	for index, entry := range entries {
		fields, ok := entry.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: artifacts[%d] must be a mapping, not %s", ReleasePath, index, yamlKind(entry))
		}
		artifactType, err := requiredArtifactField(fields, "type", index)
		if err != nil {
			return nil, err
		}
		name, err := requiredArtifactField(fields, "name", index)
		if err != nil {
			return nil, err
		}
		path, _, err := optionalArtifactField(fields, "path", index)
		if err != nil {
			return nil, err
		}
		declared = append(declared, DeclaredArtifact{Type: artifactType, Name: name, Path: path})
	}
	return declared, nil
}

func requiredArtifactField(fields map[string]any, key string, index int) (string, error) {
	value, present, err := optionalArtifactField(fields, key, index)
	if err != nil {
		return "", err
	}
	if !present || isBlank(value) {
		return "", fmt.Errorf("%s: artifacts[%d] has no %s", ReleasePath, index, key)
	}
	return value, nil
}

func optionalArtifactField(fields map[string]any, key string, index int) (string, bool, error) {
	value := fields[key]
	if value == nil {
		return "", false, nil
	}
	if isYamlCollection(value) {
		return "", false, fmt.Errorf("%s: artifacts[%d].%s must be a scalar, not %s", ReleasePath, index, key, yamlKind(value))
	}
	return yamlString(value), true, nil
}

// ParseDeployment reads .config/qits/deployments.yml: the application and its resources; both
// empty for an empty file.
//
// A flat key: value file whose values carry colons and commas (resources: postgresql:db,
// idp:client); none of them is followed by a space, so YAML reads each value as one plain
// string. Only application: and resources: are read here; the routing, host, health and
// navigation keys are the deployer's.
//
// It is an error when the file is not a YAML mapping, or either key holds a list or a mapping
// rather than a string.
func ParseDeployment(deploymentsYml string) (Deployment, error) {
	fields, err := YamlMapping(DeploymentsPath, deploymentsYml)
	if err != nil {
		return Deployment{}, err
	}
	application, _, err := deploymentScalar(fields, "application")
	if err != nil {
		return Deployment{}, err
	}
	resources, hasResources, err := deploymentScalar(fields, "resources")
	if err != nil {
		return Deployment{}, err
	}
	var entries []string
	if hasResources {
		for _, entry := range strings.Split(resources, ",") {
			if trimmed := javaTrim(entry); trimmed != "" {
				entries = append(entries, trimmed)
			}
		}
	}
	deployment := Deployment{Resources: entries}
	if !isBlank(application) {
		deployment.Application = javaTrim(application)
	}
	return deployment, nil
}

func deploymentScalar(fields map[string]any, key string) (string, bool, error) {
	value := fields[key]
	if value == nil {
		return "", false, nil
	}
	if isYamlCollection(value) {
		return "", false, fmt.Errorf("%s: %s must be a string, not %s", DeploymentsPath, key, yamlKind(value))
	}
	return yamlString(value), true, nil
}
