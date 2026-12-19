package app

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/api"
	"github.com/langbot-app/langbot-cli/internal/config"
	"github.com/langbot-app/langbot-cli/internal/i18n"
	"github.com/langbot-app/langbot-cli/internal/result"
)

// SkillPush publishes one complete directory and verifies the resulting revision.
func (s *Service) SkillPush(ctx context.Context, name, directory, revision string, dryRun bool, options CheckOptions) (Result, error) {
	revision = strings.TrimSpace(revision)
	if err := api.ValidateResourceID(name); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(revision) == "" {
		return Result{}, result.New("input", i18n.T("Skill base_revision must be a non-empty string"))
	}
	return withSkillDirectory(ctx, directory, func(ctx context.Context, filename string) (Result, error) {
		preflight, err := s.skillPackagePreflight(ctx, dryRun, options)
		if err != nil {
			return Result{Meta: preflight.Meta()}, err
		}
		file, err := os.Open(filename)
		if err != nil {
			return Result{Meta: preflight.Meta()}, result.New("input", i18n.T("Unable to read upload file"))
		}
		defer file.Close()
		return s.applySkillPackage(ctx, preflight, name, revision, filepath.Base(filename), file, dryRun)
	})
}

func (s *Service) skillPackagePreflight(ctx context.Context, preview bool, options CheckOptions, previewAlternatives ...string) (WritePreflight, error) {
	operation := "skill.package.publish"
	if preview {
		operation = "skill.package.preview"
	}
	if config.IsMember(ctx) {
		// Core omits native package routes from the member catalog. The subsequent
		// package request enforces its own permission and revision preconditions.
		operation = "skill.get"
	}
	if preview {
		return s.readPreflight(ctx, operation, "resource.view", options, previewAlternatives...)
	}
	preflight, err := s.WritePreflight(ctx, operation, options)
	if err == nil {
		err = requireCapability(preflight, "skill.get")
	}
	return preflight, err
}

func (s *Service) applySkillPackage(ctx context.Context, preflight WritePreflight, name, baseRevision, filename string, file io.Reader, preview bool) (Result, error) {
	client, target := s.writeClient(preflight)
	data, err := client.SkillPackageUpdate(ctx, target, name, baseRevision, filename, file, preview)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	value := Result{Data: data, Meta: preflight.Meta()}
	data["server_write"] = !preview
	if preview {
		data["operation"] = "skill.package.preview"
		return value, nil
	}
	data["operation"] = "skill.package.publish"
	return value, verifySkillPublication(ctx, client, target, name, data)
}

func verifySkillPublication(ctx context.Context, client api.Client, target api.Target, name string, data map[string]any) error {
	current, err := client.SkillGet(ctx, target, name)
	if err != nil {
		return readbackError(err)
	}
	if current["revision"] != data["proposed_revision"] {
		return verificationError(i18n.T("Skill revision differs after package publication"))
	}
	data["verified"], data["skill"] = true, current
	return nil
}

// SkillRestore restores a reviewed publication from the immutable package held by Core.
func (s *Service) SkillRestore(ctx context.Context, name, revision, baseRevision string, dryRun bool, options CheckOptions) (Result, error) {
	if err := api.ValidateResourceID(name); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(revision) == "" || strings.TrimSpace(baseRevision) == "" {
		return Result{}, result.New("input", i18n.T("Provide the retained revision and the current base revision"))
	}
	preview := dryRun || revision == baseRevision
	direct := api.SkillRevisionRestore
	if preview {
		direct = api.SkillRevisionPreview
	}
	var preflight WritePreflight
	var err error
	if dryRun {
		preflight, err = s.skillPackagePreflight(ctx, true, options, direct)
	} else {
		// Both write paths require the same bound target, permissions and readback.
		preflight, err = s.WritePreflight(ctx, "skill.get", options)
	}
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	client, target := s.writeClient(preflight)
	operations := preflight.Capabilities.Operations
	if operations[api.SkillRevisionPreview] || operations[api.SkillRevisionRestore] {
		if err := requireCapability(preflight, direct); err != nil {
			return Result{Meta: preflight.Meta()}, err
		}
		data, err := client.SkillRestoreRevision(ctx, target, name, revision, baseRevision, preview)
		value := Result{Meta: preflight.Meta()}
		if err != nil {
			if failure := result.AsError(err); failure.Type == "result_unknown" {
				value.Data = map[string]any{"skill_name": name, "restore_revision": revision, "base_revision": baseRevision, "server_write": "unknown"}
				failure.Message = i18n.T("Restore result unknown. Check the current revision with lbctl skill get before retrying.")
			}
			return value, err
		}
		data["operation"], data["restore_revision"], data["server_write"] = "skill.restore", revision, !preview
		value.Data = data
		if preview {
			if !dryRun {
				data["already_current"], data["dry_run"], data["verified"] = true, false, true
			}
			return value, nil
		}
		return value, verifySkillPublication(ctx, client, target, name, data)
	}
	if !dryRun && !config.IsMember(ctx) {
		for _, id := range []string{"skill.package.publish", "skill.package.preview"} {
			if err := requireCapability(preflight, id); err != nil {
				return Result{Meta: preflight.Meta()}, err
			}
		}
	}
	archive, err := client.SkillRevisionPackage(ctx, target, name, revision)
	if err != nil {
		return Result{Meta: preflight.Meta()}, err
	}
	filename := name + ".zip"
	plan, err := s.applySkillPackage(ctx, preflight, name, baseRevision, filename, bytes.NewReader(archive), true)
	if err != nil {
		return plan, err
	}
	data := plan.Data.(map[string]any)
	data["operation"], data["restore_revision"] = "skill.restore", revision
	if data["proposed_revision"] != revision {
		return plan, verificationError(i18n.T("ZIP preview produced a different revision. Nothing was published. Upgrade Core for exact restore."))
	}
	if dryRun {
		return plan, nil
	}
	if revision == baseRevision {
		data["already_current"], data["dry_run"], data["verified"] = true, false, true
		return plan, nil
	}
	value, err := s.applySkillPackage(ctx, preflight, name, baseRevision, filename, bytes.NewReader(archive), false)
	if published, ok := value.Data.(map[string]any); ok {
		published["operation"], published["restore_revision"] = "skill.restore", revision
		if err == nil && published["proposed_revision"] != revision {
			published["verified"] = false
			return value, verificationError(i18n.T("The published Skill revision differs from the requested restore revision"))
		}
	}
	return value, err
}
