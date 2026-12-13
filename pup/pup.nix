# DogeGo PUP for DogeBox / silly-pups.
# Service attr name MUST match manifest container.services[0].name ("dogego").
#
# Starts the setup wizard (no -datadir / no seeded dogecoinconf.json).
# cwd is /storage/dogego so wizard default ./dogedata → /storage/dogego/dogedata.
#
# Plain HTTP: native DogeGo -notls + DOGEGO_NO_TLS. Do NOT pin
# pre-notls revs (e.g. 9d88c34). Wizard defaults force webui_tls_local + CA install,
# and omitempty JSON makes the old setup UI treat "TLS off" as "TLS on" when saving.
#
# DogeBox proxies from a private IP: set DOGEGO_TRUST_PRIVATE_CLIENTS=1 so setup
# wallet-backup and other loopback-gated APIs accept the proxy (else 403).
# Force webui=$DBX_PUP_IP:2013 in conf + CLI (wizard defaults to localhost and
# would break the proxy right after first setup until container restart).
# DOGEGO_HEADLESS=1 / -tray=false avoid desktop tray/DBus noise in the pup.
#
# Avoid pkgs.buildGoModule: DogeBox nixpkgs sets env.CGO_ENABLED, and a
# top-level CGO_ENABLED = "0" (legacy/injected) makes evaluation fail with
# overlapping env vs derivation attributes.
#
# Includes native -notls / DOGEGO_NO_TLS. Keep src.hash / goModules outputHash in sync
# with the pinned rev, then recompute manifest.json nixFileSha256 (LF SHA-256 of this file).
{ pkgs ? import <nixpkgs> {} }:

let
  src = pkgs.fetchgit {
    url = "https://github.com/dogego-org/dogego.git";
    # v0.1.1 source lives in core/. After that commit is on dogego-org/dogego,
    # set rev to it and replace hash (and goModules outputHash below) from the
    # Nix "got: sha256-..." mismatch. The rev below is the previous pin and
    # will not match this pup until that refresh.
    rev = "f3fd3a56a628699a6fa0bf6f5ca68b7d826a67bf";
    hash = "sha256-ikmuCWwYfxCtGWZK8KHqq4uVow6niequQJXOZAnc44w=";
  };

  goModules = pkgs.stdenv.mkDerivation {
    name = "dogego-go-modules";
    inherit src;
    nativeBuildInputs = [
      pkgs.go_1_24
      pkgs.git
      pkgs.cacert
    ];
    impureEnvVars = pkgs.lib.fetchers.proxyImpureEnvVars ++ [
      "GIT_PROXY_COMMAND"
      "SOCKS_SERVER"
      "GOPROXY"
    ];
    configurePhase = ''
      runHook preConfigure
      export GOCACHE=$TMPDIR/go-cache
      export GOPATH=$TMPDIR/go
      cd core
      runHook postConfigure
    '';
    buildPhase = ''
      runHook preBuild
      export GIT_SSL_CAINFO=$NIX_SSL_CERT_FILE
      go mod vendor
      mkdir -p vendor
      runHook postBuild
    '';
    installPhase = ''
      runHook preInstall
      cp -r --reflink=auto vendor $out
      runHook postInstall
    '';
    dontFixup = true;
    outputHashMode = "recursive";
    outputHash = "sha256-xwHNyDyPMEXSY7A71/t/mGdgtoXxibiHghu8OvfVOYI=";
  };

  dogego_bin = pkgs.stdenv.mkDerivation {
    pname = "dogego";
    version = "0.1.1";
    inherit src;

    nativeBuildInputs = [ pkgs.go_1_24 ];

    dontConfigure = true;

    # v0.1.1 already keeps a non-loopback -webui in the saved conf
    # (ui.alignWebUIWithListen and the post-wizard refresh in cmd/dogego).
    # Do not postPatch those files. The old patch targets are gone and Nix would stop the build.

    buildPhase = ''
      runHook preBuild
      export GOCACHE=$TMPDIR/go-cache
      export GOPATH=$TMPDIR/go
      export GO111MODULE=on
      export GOTOOLCHAIN=local
      export CGO_ENABLED=0
      export GOPROXY=off
      export GOSUMDB=off
      cd core
      rm -rf vendor
      cp -r --reflink=auto ${goModules} vendor
      go build -mod=vendor -trimpath -ldflags="-s -w" -o dogego ./cmd/dogego
      runHook postBuild
    '';

    installPhase = ''
      runHook preInstall
      mkdir -p $out/bin
      cp dogego $out/bin/dogego
      runHook postInstall
    '';
  };

  dogego = pkgs.writeShellScriptBin "run.sh" ''
    set -euo pipefail

    WORKDIR="/storage/dogego"
    WEBUI_PORT="2013"
    BIND="''${DBX_PUP_IP:-0.0.0.0}"
    WEBUI="''${BIND}:''${WEBUI_PORT}"

    mkdir -p "$WORKDIR/dogedata" \
      "$WORKDIR/.config/DogeGo" \
      "$WORKDIR/.local/share" \
      "$WORKDIR/.cache"
    chmod -R u+rwX "$WORKDIR" || true

    # Drop stale conf from older pup builds that enabled local HTTPS / CA install.
    if [ -f "$WORKDIR/dogecoinconf.json" ]; then
      if [ ! -d "$WORKDIR/dogedata/mainnet" ] \
         && [ ! -d "$WORKDIR/dogedata/testnet" ] \
         && [ ! -d "$WORKDIR/mainnet" ] \
         && [ ! -d "$WORKDIR/testnet" ]; then
        rm -f "$WORKDIR/dogecoinconf.json"
        rm -f "$WORKDIR/.config/DogeGo/dogecoinconf.json"
      fi
    fi
    # Keep conf aligned with the pup IP: wizard defaults write localhost:2013, which
    # breaks the DogeBox reverse proxy after setup until the container restarts.
    CONF="$WORKDIR/dogecoinconf.json"
    if [ ! -f "$CONF" ] && [ -f "$WORKDIR/.config/DogeGo/dogecoinconf.json" ]; then
      CONF="$WORKDIR/.config/DogeGo/dogecoinconf.json"
    fi
    if [ -f "$CONF" ] && command -v ${pkgs.python3}/bin/python3 >/dev/null 2>&1; then
      ${pkgs.python3}/bin/python3 - "$CONF" "$WEBUI" <<'PY' || true
import json, sys
path, webui = sys.argv[1], sys.argv[2]
try:
    with open(path, encoding="utf-8") as f:
        conf = json.load(f)
except Exception:
    raise SystemExit(0)
changed = False
for k, v in (
    ("webui", webui),
    ("webui_tls_local", False),
    ("rpc_tls_local", False),
    ("local_tls_trust_ca", False),
    ("no_tls", True),
    ("tray", False),
    ("nobrowser", True),
):
    if conf.get(k) != v:
        conf[k] = v
        changed = True
for k in ("webui_tls_cert", "webui_tls_key", "rpc_tls_cert", "rpc_tls_key"):
    if conf.pop(k, None) is not None:
        changed = True
if changed:
    with open(path, "w", encoding="utf-8") as f:
        json.dump(conf, f, indent=2)
        f.write("\n")
    print("DogeGo pup: aligned conf", path, "webui=", webui)
PY
    fi

    cd "$WORKDIR"

    echo "DogeGo pup: HTTP webui=$WEBUI workdir=$WORKDIR (native -notls, trust private clients, headless)"
    exec ${pkgs.coreutils}/bin/env \
      HOME="$WORKDIR" \
      XDG_CONFIG_HOME="$WORKDIR/.config" \
      XDG_DATA_HOME="$WORKDIR/.local/share" \
      XDG_CACHE_HOME="$WORKDIR/.cache" \
      DOGEGO_NO_TLS=1 \
      DOGEGO_NOTLS=1 \
      DOGEGO_TRUST_PRIVATE_CLIENTS=1 \
      DOGEGO_HEADLESS=1 \
      ${dogego_bin}/bin/dogego node \
        -webui "$WEBUI" \
        -nobrowser \
        -tray=false \
        -notls
  '';

  monitor = pkgs.stdenv.mkDerivation {
    pname = "dogego-monitor";
    version = "0.1.1";
    src = ./monitor;
    nativeBuildInputs = [ pkgs.go_1_24 ];
    dontConfigure = true;
    buildPhase = ''
      export GOCACHE=$TMPDIR/go-cache
      export GOPATH=$TMPDIR/go
      export GO111MODULE=off
      export CGO_ENABLED=0
      go build -trimpath -ldflags="-s -w" -o monitor monitor.go
    '';
    installPhase = ''
      mkdir -p $out/bin
      cp monitor $out/bin/monitor
    '';
  };
in
{
  inherit dogego monitor;
}
