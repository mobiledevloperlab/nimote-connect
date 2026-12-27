# Shared by the commercial macOS build and packaging scripts.
find_garble() {
  local executable install_dir
  if ! executable="$(command -v garble)"; then
    install_dir="$(go env GOBIN)"
    if [[ -z "$install_dir" ]]; then
      install_dir="$(go env GOPATH)"
      install_dir="${install_dir%%:*}/bin"
    fi
    executable="$install_dir/garble"
  fi
  if [[ ! -x "$executable" || "$("$executable" version | sed -n '1p')" != "mvdan.cc/garble v0.18.0" ]]; then
    echo "Install the release compiler with: go install mvdan.cc/garble@v0.18.0" >&2
    return 1
  fi
  printf '%s\n' "$executable"
}
