package workflow

// A private chat shares the container image's login volume at /home/node, because
// a persistent copy of a login breaks the next token refresh. To keep a private
// chat from writing conversation files into /home/node—and to let private and
// regular chats run concurrently—each private turn gets its own isolated HOME at
// privateHomeDir inside its container. Logins and config are seeded from
// /home/node before the turn, and only credential files that were created or
// modified during the turn are atomically synced back when it ends.
//
// Ephemeral conversation, log, cache, and crash directories are skipped when
// seeding privateHomeDir so concurrent chats never interfere and startup stays
// fast.

const privateHomeDir = "/tmp/unire-private-home"

const privateHomeTrees = ".claude .codex .grok .gemini .antigravity* .config .local/share/antigravity* .local/share/keyrings"

const privateAuthFind = `\( -name '.credentials.json' -o -iname 'auth*.json' -o -iname '*credential*' -o -path './.local/share/keyrings/*' \)`

// privateHomePrepare seeds an isolated HOME ($priv) from the shared login volume
// ($shared) and records a baseline of credential files in $base so only logins
// refreshed during the turn are synced back later.
const privateHomePrepare = `shared=${UNIRE_SHARED_HOME:-/home/node}
priv=${HOME:-` + privateHomeDir + `}
if [ "$priv" = "$shared" ]; then priv=` + privateHomeDir + `; fi
base=${UNIRE_PRIVATE_BASE:-/tmp/unire-private-auth-base}
rm -rf "$priv" "$base"
mkdir -p "$priv" "$base" || exit 1
if [ -d "$shared" ]; then
  (cd "$shared" && for tree in ` + privateHomeTrees + `; do
    [ -d "$tree" ] || continue
    (cd "$shared/$tree" && find . -type f \
      ! -path '*/cache/*' ! -path '*/crashes/*' ! -path '*/log/*' ! -path '*/logs/*' \
      ! -path '*/projects/*' ! -path '*/sessions/*' ! -path '*/brain/*' \
      ! -path '*/staging/*' ! -path '*/tmp/*') > "$base/list" 2>/dev/null || true
    while IFS= read -r rel; do
      [ -n "$rel" ] || continue
      rel="$tree/${rel#./}"
      mkdir -p "$priv/$(dirname "$rel")" || exit 1
      if [ -f "$shared/$rel" ]; then cp -a "$shared/$rel" "$priv/$rel" 2>/dev/null || true; fi
    done < "$base/list"
    rm -f "$base/list"
  done) || exit 1
fi
for rf in .claude.json .gitconfig; do
  if [ -f "$shared/$rf" ]; then cp -a "$shared/$rf" "$priv/$rf" 2>/dev/null || true; fi
done
(cd "$priv" && find . -type f ` + privateAuthFind + `) > "$base/authlist" 2>/dev/null || true
while IFS= read -r rel; do
  [ -n "$rel" ] || continue
  rel=${rel#./}
  mkdir -p "$base/$(dirname "$rel")" || exit 1
  cp -a "$priv/$rel" "$base/$rel" || exit 1
done < "$base/authlist"
rm -f "$base/authlist"
: > "$base/READY" || exit 1
`

// privateHomeSyncLogins atomically copies any credential file created or modified
// during the private turn back to $shared, then removes $priv and $base.
// It does nothing when preparation did not finish.
const privateHomeSyncLogins = `shared=${UNIRE_SHARED_HOME:-/home/node}
priv=${HOME:-` + privateHomeDir + `}
if [ "$priv" = "$shared" ]; then priv=` + privateHomeDir + `; fi
base=${UNIRE_PRIVATE_BASE:-/tmp/unire-private-auth-base}
[ -f "$base/READY" ] || exit 0
if [ -d "$priv" ]; then
  (cd "$priv" && find . -type f ` + privateAuthFind + `) > "$base/authlive" 2>/dev/null || true
  while IFS= read -r rel; do
    [ -n "$rel" ] || continue
    rel=${rel#./}
    if [ ! -f "$base/$rel" ] || ! cmp -s "$priv/$rel" "$base/$rel"; then
      mkdir -p "$shared/$(dirname "$rel")"
      tmp="$shared/$rel.unire-tmp.$$"
      cp -a "$priv/$rel" "$tmp" && mv -f "$tmp" "$shared/$rel"
    fi
  done < "$base/authlive"
fi
rm -rf "$priv" "$base"
`
