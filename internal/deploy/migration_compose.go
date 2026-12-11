package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/langbot-app/langbot-cli/internal/telemetry"
)

type MigrationMounts struct {
	image  string
	mounts map[string]string
}

func CheckAdoptedMigrationPolicy(ctx context.Context, runner Runner, record Record) error {
	config, err := runner.Compose(telemetry.PrivateCommand(ctx), record, "config", "--format", "json")
	if err != nil {
		return err
	}
	var layout struct {
		Services map[string]struct{ Restart string }
	}
	if err = json.Unmarshal([]byte(config.Stdout), &layout); err != nil {
		return err
	}
	for name, service := range layout.Services {
		if service.Restart == "always" || service.Restart == "unless-stopped" {
			return fmt.Errorf("disable the restart policy for %s in the adopted Compose project and apply it before migration", name)
		}
	}
	return nil
}

func ResolveMigrationMounts(ctx context.Context, runner Runner, record Record) (MigrationMounts, error) {
	layout := MigrationMounts{mounts: map[string]string{}}
	for _, service := range []string{"langbot", "langbot_plugin_runtime"} {
		ids, err := runner.Compose(ctx, record, "ps", "--all", "--quiet", service)
		if err != nil {
			return layout, err
		}
		containers := strings.Fields(ids.Stdout)
		if len(containers) != 1 {
			return layout, fmt.Errorf("expected one installed %s container", service)
		}
		details, err := runner.Docker(ctx, "inspect", "--format", "{{json .Mounts}}", containers[0])
		if err != nil {
			return layout, err
		}
		var mounts []struct{ Type, Source, Name, Destination string }
		if err = json.Unmarshal([]byte(details.Stdout), &mounts); err != nil {
			return layout, err
		}
		for _, mount := range mounts {
			if mount.Destination != "/app/data" && !strings.HasPrefix(mount.Destination, "/app/data/") {
				continue
			}
			if service != "langbot" && mount.Destination == "/app/data" {
				return layout, errors.New("separate plugin data root is not supported")
			}
			source := mount.Source
			if mount.Type == "volume" {
				source = mount.Name
			} else if mount.Type != "bind" {
				return layout, fmt.Errorf("unsupported data mount: %s", mount.Type)
			}
			layout.mounts[mount.Destination] = "type=" + mount.Type + ",src=" + source + ",readonly"
		}
		if service == "langbot" {
			image, err := runner.Docker(ctx, "inspect", "--format", "{{.Image}}", containers[0])
			if err != nil {
				return layout, err
			}
			layout.image = strings.TrimSpace(image.Stdout)
		}
	}
	if layout.mounts["/app/data"] == "" {
		return layout, errors.New("Core data mount not found")
	}
	return layout, nil
}

const migrationVolumeCopy = `import os, sys, json, shutil, stat
from pathlib import Path
dst=Path('/out'); copy=sys.argv[1]=='copy'; mounts=[Path(p).relative_to('/app/data') for p in sys.argv[2:]]
skipped=[]; files=0; size=0
def fail(error): raise error
if copy: owner=dst.stat()
def walk(src,base):
  global files,size
  if copy and base.parts:
    (dst/base).mkdir(mode=0o700,parents=True,exist_ok=True); os.chown(dst/base,owner.st_uid,owner.st_gid)
  for root, dirs, names in os.walk(src,onerror=fail):
    rel=base/Path(root).relative_to(src)
    for name in list(dirs):
        item=rel/name
        if item in mounts: dirs.remove(name); continue
        if item.as_posix() in ('cache','plugin-runtime/environments') or name in ('__pycache__','.cache') or (len(item.parts)==3 and item.parts[0]=='plugins' and name=='.venv'):
            dirs.remove(name); skipped.append(item.as_posix()); continue
        if (Path(root)/name).is_symlink(): raise ValueError('unsupported data symlink: '+str(item))
        if copy:
            (dst/item).mkdir(mode=0o700); os.chown(dst/item,owner.st_uid,owner.st_gid)
    for name in names:
        item=rel/name; file=Path(root)/name; metadata=file.lstat()
        if not stat.S_ISREG(metadata.st_mode): raise ValueError('unsupported data path: '+str(item))
        files+=1; size+=metadata.st_size
        if copy:
            shutil.copyfile(file,dst/item); os.chmod(dst/item,0o600|(metadata.st_mode&0o100)); os.chown(dst/item,owner.st_uid,owner.st_gid)
for index,base in enumerate(mounts): walk(Path('/input-'+str(index)),base)
print(json.dumps(dict(files=files,bytes=size,skipped=sorted(skipped),config='' if copy else Path('/input-0/config.yaml').read_text())))`

func (layout MigrationMounts) Data(ctx context.Context, runner Runner, destination string) (MigrationSize, []string, []byte, error) {
	args := []string{"run", "--rm", "--network", "none", "--user", "0:0"}
	mounts := []string{}
	for destination := range layout.mounts {
		mounts = append(mounts, destination)
	}
	slices.Sort(mounts)
	for index, mount := range mounts {
		args = append(args, "--mount", layout.mounts[mount]+fmt.Sprintf(",dst=/input-%d", index))
	}
	mode := "inspect"
	if destination != "" {
		mode = "copy"
		args = append(args, "--mount", "type=bind,src="+destination+",dst=/out")
	}
	args = append(args, "--entrypoint", "python", layout.image, "-c", migrationVolumeCopy, mode)
	args = append(args, mounts...)
	output, err := runner.Docker(telemetry.PrivateCommand(ctx), args...)
	var inspection struct {
		MigrationSize
		Skipped []string
		Config  string
	}
	if err == nil {
		err = json.Unmarshal([]byte(output.Stdout), &inspection)
	}
	return inspection.MigrationSize, inspection.Skipped, []byte(inspection.Config), err
}
