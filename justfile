set dotenv-load := true

# Default task
@default:
  just --list

install:
  go mod download
  go tool commitlint 

# Build the binary
build: generate
  CGO_ENABLED=0 go build -o readflow main.go

run *args: 
  go run main.go {{args}}

# Generate GraphQL clients
generate:
  go generate ./...

# Run tests
test:
  go test ./...

# Download GraphQL schemas
download-schemas:
  go tool gquil introspection generate-sdl https://graphql.anilist.co > schemas/anilist/schema.gql
  go tool gquil introspection generate-sdl https://api.hardcover.app/v1/graphql -H 'Authorization: Bearer {{env_var("HARDCOVER_TOKEN")}}' > schemas/hardcover/schema.gql

# Bump version (stable releases only - an existing rc suffix is stripped)
version:
  #!/usr/bin/env bash
  set -euo pipefail
  NEW_VERSION=$(git cliff --bumped-version)
  NEW_VERSION="${NEW_VERSION%%-rc*}"
  read -p "Bumping version to $NEW_VERSION, continue? "
  git tag -f "$NEW_VERSION"

# Tag the next prerelease; the rc number auto-increments per version
@rc:
  #!/usr/bin/env bash
  set -euo pipefail
  # git-cliff may suggest the next rc directly; only the base matters
  BASE=$(git cliff --bumped-version)
  BASE="${BASE%%-rc*}"
  if git rev-parse -q --verify "refs/tags/$BASE" >/dev/null; then
    echo "$BASE is already tagged - commit something or bump the stable version first" >&2
    exit 1
  fi
  LAST=$(git tag --list "$BASE-rc.*" --sort=-v:refname | head -1)
  NUMBER=1
  if [ -n "$LAST" ]; then
    NUMBER=$(( ${LAST##*-rc.} + 1 ))
  fi
  TAG="$BASE-rc.$NUMBER"
  read -p "Tagging prerelease $TAG, continue? "
  git tag -f "$TAG"
