#!/usr/bin/env bash
set -euo pipefail

REPO="MunifTanjim/argus"
BINARY_NAME="argus"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"

info() {
  printf "\033[0;34m%s\033[0m\n" "$1"
}

success() {
  printf "\033[0;32m%s\033[0m\n" "$1"
}

error() {
  printf "\033[0;31mError: %s\033[0m\n" "$1" >&2
  exit 1
}

detect_os() {
  local os
  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  case "$os" in
  linux) echo "linux" ;;
  darwin) echo "darwin" ;;
  *) error "Unsupported operating system: $os" ;;
  esac
}

detect_arch() {
  local arch
  arch="$(uname -m)"
  case "$arch" in
  x86_64 | amd64) echo "amd64" ;;
  arm64 | aarch64) echo "arm64" ;;
  *) error "Unsupported architecture: $arch" ;;
  esac
}

check_command() {
  command -v "$1" >/dev/null 2>&1
}

fetch() {
  local url="$1" output="${2:-}"
  if check_command curl; then
    if [ -n "$output" ]; then
      curl -fsSL "$url" -o "$output"
    else
      curl -fsSL "$url"
    fi
  elif check_command wget; then
    if [ -n "$output" ]; then
      wget -qO "$output" "$url"
    else
      wget -qO- "$url"
    fi
  else
    error "curl or wget is required but neither is installed."
  fi
}

latest_tag() {
  if check_command gh; then
    gh release view --repo "$REPO" --json tagName --jq .tagName
  else
    fetch "https://api.github.com/repos/${REPO}/releases/latest" |
      grep '"tag_name"' | head -n1 | cut -d'"' -f4
  fi
}

download_asset() {
  local tag="$1" name="$2" output="$3"
  if check_command gh; then
    gh release download "$tag" --repo "$REPO" --pattern "$name" --output "$output" --clobber
  else
    fetch "https://github.com/${REPO}/releases/download/${tag}/${name}" "$output"
  fi
}

sha256_of() {
  if check_command sha256sum; then
    sha256sum "$1" | cut -d' ' -f1
  elif check_command shasum; then
    shasum -a 256 "$1" | cut -d' ' -f1
  else
    error "sha256sum or shasum is required but neither is installed."
  fi
}

main() {
  info "Installing $BINARY_NAME..."

  # tmp_path and sum_path stay global: the EXIT trap runs after main returns.
  local os arch tag asset_name install_path expected actual

  os="$(detect_os)"
  arch="$(detect_arch)"

  info "Detected platform: ${os}-${arch}"

  mkdir -p "$INSTALL_DIR"

  install_path="${INSTALL_DIR}/${BINARY_NAME}"

  tag="$(latest_tag)"
  [ -n "$tag" ] || error "Failed to resolve latest release tag from ${REPO}."

  info "Latest version: ${tag}"

  asset_name="${BINARY_NAME}-${tag}-${os}-${arch}"

  # Download next to the target and rename over it: writing a running binary in place fails with "text file busy".
  tmp_path="${install_path}.tmp.$$"
  sum_path="${tmp_path}.sha256"
  trap 'rm -f "$tmp_path" "$sum_path"' EXIT

  info "Downloading ${asset_name} from ${REPO}..."
  if ! download_asset "$tag" "$asset_name" "$tmp_path"; then
    error "Failed to download binary. Please check if the release exists and you have access."
  fi
  if ! download_asset "$tag" "${asset_name}.sha256" "$sum_path"; then
    error "Failed to download checksum for ${asset_name}."
  fi

  expected="$(cut -d' ' -f1 "$sum_path" | tr '[:upper:]' '[:lower:]')"
  actual="$(sha256_of "$tmp_path")"
  if [ "${#expected}" -ne 64 ]; then
    error "Malformed checksum file for ${asset_name}."
  fi
  if [ "$actual" != "$expected" ]; then
    error "Checksum mismatch for ${asset_name}: got ${actual}, want ${expected}."
  fi

  chmod +x "$tmp_path"

  if ! "$tmp_path" --version >/dev/null 2>&1; then
    error "Installation verification failed"
  fi

  mv -f "$tmp_path" "$install_path"

  success "Successfully installed $BINARY_NAME to $install_path"

  if [[ ":$PATH:" != *":$INSTALL_DIR:"* ]]; then
    cat <<EOF

Note: \$INSTALL_DIR is not in your PATH.
Add it to your shell configuration:

  export PATH="\$PATH:$INSTALL_DIR"

EOF
  fi

  case "${SHELL:-$(ps -o comm= -p $PPID)}" in
  *zsh)
    cat <<EOF

To enable zsh completions, run the following command:

  ${BINARY_NAME} completion install
  # or
  ${BINARY_NAME} completion zsh > "\${fpath[1]}/_${BINARY_NAME}"

EOF
    ;;
  esac

}

main
