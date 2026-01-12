#!/usr/bin/env bash
set -euo pipefail

repo_root="$(git rev-parse --show-toplevel 2>/dev/null || true)"
if [ -z "${repo_root}" ]; then
  echo "error: 当前目录不是 git 仓库" >&2
  exit 1
fi

cd "${repo_root}"

git config core.hooksPath .githooks
chmod +x .githooks/pre-commit

echo "已安装 git hooks（core.hooksPath=.githooks）"

