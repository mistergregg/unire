package workflow

// A private chat shares the agent login volume with every other chat, because a
// copy of a login breaks the next token refresh. The conversation the agent
// writes into that home must not stay there. These scripts copy the home trees
// that hold conversations (not the login files), then put them back when the
// turn ends, so a refresh of the login is kept and the chat is not.
//
// Cache and crash directories are left alone: they are large, and the
// conversation is not stored in them.

const privateHomeTrees = ".claude .codex .grok .gemini .antigravity .config/antigravity .local/share/antigravity"

// privateHomeSnapshot copies those trees aside, leaving login files out of the copy.
const privateHomeSnapshot = `home=${HOME:-/home/node}
snap=/tmp/unire-private-home
rm -rf "$snap"
mkdir -p "$snap"
for tree in ` + privateHomeTrees + `; do
  src="$home/$tree"
  [ -d "$src" ] || continue
  find "$src" -type f ! -path '*/cache/*' ! -path '*/crashes/*' \
    ! -name '.credentials.json' ! -name 'auth.json' ! -name 'gemini-credentials.json' > "$snap/list" || true
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    rel=${f#"$home/"}
    mkdir -p "$snap/$(dirname "$rel")"
    cp -a "$f" "$snap/$rel" || exit 1
  done < "$snap/list"
  rm -f "$snap/list"
done
if [ -f "$home/.claude.json" ]; then cp -a "$home/.claude.json" "$snap/.claude.json"; fi
: > "$snap/READY"
`

// privateHomeRestore puts the copy back. Login files are never replaced, so a
// token refresh during the turn stays. Files the turn created are removed.
// It does nothing when the snapshot did not finish.
const privateHomeRestore = `home=${HOME:-/home/node}
snap=/tmp/unire-private-home
[ -f "$snap/READY" ] || exit 0
for tree in ` + privateHomeTrees + `; do
  src="$home/$tree"
  [ -d "$src" ] || continue
  find "$src" -type f ! -path '*/cache/*' ! -path '*/crashes/*' \
    ! -name '.credentials.json' ! -name 'auth.json' ! -name 'gemini-credentials.json' > /tmp/unire-private-live || true
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    rel=${f#"$home/"}
    if [ -f "$snap/$rel" ]; then
      cmp -s "$f" "$snap/$rel" || cp -a "$snap/$rel" "$f"
    else
      rm -f "$f"
    fi
  done < /tmp/unire-private-live
  rm -f /tmp/unire-private-live
done
for tree in ` + privateHomeTrees + `; do
  [ -d "$snap/$tree" ] || continue
  find "$snap/$tree" -type f > /tmp/unire-private-back || true
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    rel=${f#"$snap/"}
    if [ ! -f "$home/$rel" ]; then
      mkdir -p "$home/$(dirname "$rel")"
      cp -a "$f" "$home/$rel"
    fi
  done < /tmp/unire-private-back
  rm -f /tmp/unire-private-back
done
if [ -f "$snap/.claude.json" ]; then
  cp -a "$snap/.claude.json" "$home/.claude.json"
else
  rm -f "$home/.claude.json"
fi
`
