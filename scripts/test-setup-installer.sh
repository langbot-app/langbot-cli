#!/bin/sh
# Verify argument boundaries and that an invalid checksum never runs the binary.
set -eu
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
export LBCTL_INSTALL_DIR="$root/with spaces" HOME="$root" PATH="$root:$PATH" TEST_FILES="$root"
cat > "$root/curl" <<'MOCK'
#!/bin/sh
set -eu
case "$2" in
  */checksums.txt)
    if command -v sha256sum >/dev/null; then digest=$(sha256sum "$TEST_FILES/tool"); else digest=$(shasum -a 256 "$TEST_FILES/tool"); fi
    if [ "${BAD:-}" = yes ]; then digest=$(printf '%064d' 0); fi
    for os in linux darwin; do for arch in amd64 arm64; do
      printf '%s  lbctl_%s_%s\n' "${digest%% *}" "$os" "$arch"
    done; done > "$4" ;;
  */lbctl_*) test "${NO_DOWNLOAD:-}" != yes || exit 1; cp "$TEST_FILES/tool" "$4" ;;
  *) exit 1 ;;
esac
MOCK
cat > "$root/tool" <<'MOCK'
#!/bin/sh
printf '%s\n' "$@" > "$TEST_FILES/args"
MOCK
chmod 700 "$root/curl"
run_install() { sh install.sh "$@" > "$root/out" 2>&1; }
run_install
test ! -e "$root/args"
if run_install --setup; then exit 1; fi
if (export BAD=yes; run_install --setup --endpoint https://core.example); then exit 1; fi
test ! -e "$root/args"
run_install --setup --endpoint https://core.example --name 'lab desk' --foreground --no-browser || { cat "$root/out"; exit 1; }
printf '%s\n' setup --endpoint https://core.example --name 'lab desk' --foreground --no-browser > "$root/expected"
cmp "$root/expected" "$root/args"

# A repeat invocation goes directly to setup after checking the installed
# binary against the selected release. A different binary must be replaced.
rm "$root/args"
(export NO_DOWNLOAD=yes; run_install --setup --endpoint https://core.example --no-browser)
printf '%s\n' setup --endpoint https://core.example --no-browser > "$root/expected"
cmp "$root/expected" "$root/args"
printf 'exit 1\n' >> "$LBCTL_INSTALL_DIR/lbctl"
if (export NO_DOWNLOAD=yes; run_install --setup --endpoint https://core.example); then exit 1; fi
run_install --setup --endpoint https://core.example
cmp "$root/tool" "$LBCTL_INSTALL_DIR/lbctl"
