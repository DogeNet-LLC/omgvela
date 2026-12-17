#!/usr/bin/env bash
set -euo pipefail
export CGO_ENABLED=0
out=${1:-dist}
version=$(node -p 'require("./package.json").version')
flags="-s -w -X main.version=$version -X main.commit=$(git rev-parse --short HEAD)"
# Release platforms are the launcher's optional dependencies, named <node os>-<node arch>.
platforms=$(node -p 'Object.keys(require("./package.json").optionalDependencies).map(n => n.split("/")[1].replace(/^omgvela-/, "")).join(" ")')
for platform in $platforms; do
  os=${platform%-*} arch=${platform#*-}
  export GOOS=${os/win32/windows} GOARCH=${arch/x64/amd64}
  deps=$(go list -deps ./cmd/...)
  if grep -qx runtime/cgo <<<"$deps"; then exit 1; fi
  dir="$out/$platform"
  mkdir -p "$dir"
  if [[ $GOOS == windows ]]; then
    go build -trimpath -ldflags "$flags" -o "$dir/omgvela.exe" ./cmd/omgvela
    go build -trimpath -ldflags "-s -w -H=windowsgui" -o "$dir/omgvelad.exe" ./cmd/omgvelad
    (cd "$dir" && zip -q "../omgvela-$platform.zip" ./*.exe)
  else
    go build -trimpath -ldflags "$flags" -o "$dir/omgvela" ./cmd/omgvela
    tar -czf "$out/omgvela-$platform.tar.gz" -C "$dir" omgvela
  fi
done
(cd "$out" && shasum -a 256 ./*.tar.gz ./*.zip > SHA256SUMS)
