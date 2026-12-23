package update

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/naterator/roscope/internal/releaseattest"
)

const (
	githubReleaseRepository = "naterator/roscope"
	releasePredicate        = "https://in-toto.io/attestation/release/v0.2"
)

func defaultAssetVerifier(client Client) AssetVerifier {
	return func(ctx context.Context, release Release, asset Asset, checksum string) error {
		return verifyReleaseAttestation(ctx, client, release.Tag, asset.Name, checksum)
	}
}

func verifyReleaseAttestation(ctx context.Context, client Client, tag, assetName, checksum string) error {
	ctx, cancel := context.WithTimeout(ctx, defaultMetadataTimeout)
	defer cancel()
	refURL := strings.TrimRight(client.APIBase, "/") + "/repos/" + githubReleaseRepository + "/git/ref/tags/" + url.PathEscape(tag)
	var ref struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := getJSON(ctx, client, refURL, &ref); err != nil {
		return fmt.Errorf("resolve release tag %q: %w", tag, err)
	}
	if ref.Ref != "refs/tags/"+tag {
		return fmt.Errorf("GitHub returned a different ref for release %q", tag)
	}
	digestBytes, err := hex.DecodeString(ref.Object.SHA)
	if err != nil {
		return fmt.Errorf("invalid digest for release tag %q: %w", tag, err)
	}
	algorithm := ""
	switch len(digestBytes) {
	case 20:
		algorithm = "sha1"
	case 32:
		algorithm = "sha256"
	default:
		return fmt.Errorf("unexpected digest length for release tag %q", tag)
	}

	var listing struct {
		Attestations []struct {
			Initiator string          `json:"initiator"`
			Bundle    json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	refChecksum := hex.EncodeToString(digestBytes)
	attestationsURL := strings.TrimRight(client.APIBase, "/") + "/repos/" + githubReleaseRepository + "/attestations/" + algorithm + ":" + refChecksum + "?predicate_type=release&per_page=100"
	if err := getJSON(ctx, client, attestationsURL, &listing); err != nil {
		return fmt.Errorf("fetch release attestations for %q: %w", tag, err)
	}
	var verifier *releaseattest.Verifier
	var lastErr error
	for _, candidate := range listing.Attestations {
		if candidate.Initiator != "github" || len(candidate.Bundle) == 0 || string(candidate.Bundle) == "null" {
			continue
		}
		if verifier == nil {
			verifier, err = releaseattest.NewVerifier(ctx, client.HTTP)
			if err != nil {
				return fmt.Errorf("load GitHub release trust roots: %w", err)
			}
		}
		payload, verifyErr := verifier.Verify(ctx, candidate.Bundle)
		if verifyErr != nil {
			lastErr = verifyErr
			continue
		}
		if matchErr := matchReleaseAsset(payload, tag, algorithm, refChecksum, assetName, checksum); matchErr != nil {
			lastErr = matchErr
			continue
		}
		return nil
	}
	if lastErr != nil {
		return fmt.Errorf("no valid attestation for %q in release %q: %w", assetName, tag, lastErr)
	}
	return fmt.Errorf("no GitHub release attestation found for %q. Publish an immutable release with its assets attached", tag)
}

func getJSON(ctx context.Context, client Client, endpoint string, output any) error {
	body, err := client.get(ctx, endpoint, maxMetadata)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, output)
}

func matchReleaseAsset(payload []byte, tag, refAlgorithm, refChecksum, assetName, checksum string) error {
	var statement struct {
		Type          string `json:"_type"`
		PredicateType string `json:"predicateType"`
		Predicate     struct {
			Repository string `json:"repository"`
			Tag        string `json:"tag"`
		} `json:"predicate"`
		Subjects []struct {
			Name   string            `json:"name"`
			Digest map[string]string `json:"digest"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(payload, &statement); err != nil {
		return fmt.Errorf("decode signed release statement: %w", err)
	}
	if statement.Type != "https://in-toto.io/Statement/v1" || statement.PredicateType != releasePredicate {
		return errors.New("signed statement is not a GitHub release attestation")
	}
	if statement.Predicate.Repository != githubReleaseRepository || statement.Predicate.Tag != tag {
		return errors.New("signed statement names a different repository or release tag")
	}
	var refMatches, assetMatches bool
	for _, subject := range statement.Subjects {
		refMatches = refMatches || strings.EqualFold(subject.Digest[refAlgorithm], refChecksum)
		assetMatches = assetMatches || subject.Name == assetName && strings.EqualFold(subject.Digest["sha256"], checksum)
	}
	if !refMatches {
		return errors.New("signed statement does not match the release tag object digest")
	}
	if !assetMatches {
		return errors.New("signed statement does not match the downloaded asset name and SHA-256")
	}
	return nil
}
