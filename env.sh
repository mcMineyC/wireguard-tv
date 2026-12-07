_WG_ENV_SOURCE="${BASH_SOURCE[0]}"
_WG_ROOT="$(CDPATH= cd -- "$(dirname -- "$_WG_ENV_SOURCE")" && pwd)"
export GOROOT="$_WG_ROOT/go-1.15.15"
export PATH="$GOROOT/bin:$PATH"
export GO111MODULE=on
unset _WG_ENV_SOURCE _WG_ROOT
