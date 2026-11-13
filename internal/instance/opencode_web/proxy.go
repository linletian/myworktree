package opencode_web

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"myworktree/internal/authq"
	"myworktree/internal/framework"
)

// ProxyHandler returns a single reverse-proxy handler for ALL
// opencode-web instances. Registered once at /__opencode/ in the
// main mux. The path format is /__opencode/<id>/<rest...>.
//
// Each request:
//   - extracts the instance id from the first path segment
//   - looks up the instance via the framework Manager
//   - reads the upstream host:port from the instance's KindBlob
//   - forwards <rest> to http://host:port/<rest> with Basic auth
//     (username "opencode", password = authToken)
//   - adds the x-opencode-directory=<worktree> header (SDK wire
//     spelling) for directory-less GET/HEAD requests to API paths
func ProxyHandler(m *framework.Manager, authToken string, tracker *ScopeTracker) http.Handler {
	logger := proxyLogger(m)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Path after StripPrefix is "/<id>/<rest...>".
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			http.Error(w, "missing instance id", http.StatusBadRequest)
			return
		}
		idx := strings.Index(path, "/")
		var id, rest string
		if idx < 0 {
			id = path
			rest = "/"
		} else {
			id = path[:idx]
			rest = path[idx:]
		}

		inst, err := m.Get(id)
		if err != nil {
			http.Error(w, `{"error":"instance not found"}`, http.StatusNotFound)
			return
		}
		if inst.Kind != "opencode-web" {
			http.Error(w, `{"error":"not an opencode-web instance"}`, http.StatusNotFound)
			return
		}

		host, port, worktree := readBlob(inst.KindBlob)

		if port == "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "opencode server not yet ready",
			})
			return
		}

		// Scope monitoring (WORKTREE-ISOLATION.md §4.2): classify the
		// directory this request targets BEFORE forwarding. Only
		// directory-bearing requests (or scope=project) are recorded, so
		// static assets and directory-less global endpoints do not clobber
		// a previous out-of-scope observation.
		dir, hasDir := parseDirectory(r)
		crossProject := r.URL.Query().Get("scope") == "project"
		scope := ScopeInScope
		if hasDir || crossProject {
			scope = classify(worktree, dir, crossProject)
			tracker.Record(id, ScopeState{
				Scope:        scope,
				Directory:    dir,
				CrossProject: crossProject,
			})
		}

		// Per-request access log. SSE streams through this handler at
		// high frequency, so write via the framework's *log.Logger
		// (default: io.Discard) rather than os.Stderr — that previous
		// behaviour spammed stderr in production and racy with other
		// concurrent writers. Nil logger → skip silently.
		if logger != nil {
			logger.Printf("[opencode-proxy] %s %s → http://%s:%s%s (directory=%q scope=%s)",
				r.Method, r.URL.Path, host, port, rest, dir, scope)
		}

		target := &url.URL{Scheme: "http", Host: host + ":" + port}
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.FlushInterval = -1

		origDirector := proxy.Director
		proxy.Director = func(req *http.Request) {
			origDirector(req)
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = rest
			req.URL.RawPath = ""
			// Never forward myworktree's auth query (?token=...) upstream:
			// it is a credential leak to the opencode subprocess. authq is
			// the single shared stripping path for every proxy (see
			// internal/authq).
			req.URL.RawQuery = authq.StripToken(r.URL.RawQuery)
			req.Header.Set("Authorization", "Basic "+basicAuth("opencode", authToken))
			// Default directory for directory-less GET/HEAD API calls goes
			// on the x-opencode-directory header — an input v1 and v2
			// upstreams both honor (T05). Do NOT append the legacy plain
			// ?directory= query: v2.2.7 ignores it — proven on the real
			// server by the directory-echoing /api/location contract probe
			// (plain ?directory=<external> still echoes the server cwd;
			// see contract_test.go major>=2 branch). Never overrides an
			// explicit source: existence (not non-emptiness) of any of
			// location[directory] / header / plain directory suppresses
			// the default, so an explicit-but-empty user value is
			// preserved untouched. Monitoring order in parseDirectory is
			// location[directory] first (aligned with upstream v2.2.7
			// location || header || cwd, T05-fix1/R2-02 user ruling).
			if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
				isAPIPath(rest) && worktree != "" {
				q := req.URL.Query()
				_, hasDirHeader := req.Header["X-Opencode-Directory"]
				if !hasDirHeader && !q.Has("location[directory]") && !q.Has("directory") {
					// SDK wire spelling (v2.2.7 binary): the SDK sends
					// encodeURIComponent(directory) and upstream decodes with
					// decodeURIComponent; match it exactly (QueryEscape +
					// '%20' fix == encodeURIComponent).
					req.Header.Set("x-opencode-directory", strings.ReplaceAll(url.QueryEscape(worktree), "+", "%20"))
				}
			}
			// Accept-Encoding negotiation: the HTML injection rewrites the
			// body, so a navigation request (Accept contains text/html) must
			// reach ModifyResponse uncompressed — force identity. SSE streams
			// (text/event-stream) are also forced to identity: gzip buys
			// nothing for an already-compressed event stream and can add
			// buffering latency on a live channel. Everything else
			// (JS/CSS/JSON) asks for gzip; without an explicit
			// Accept-Encoding Go's Transport negotiates gzip, transparently
			// decompresses, and strips Content-Encoding, wasting the
			// negotiated compression.
			accept := req.Header.Get("Accept")
			if strings.Contains(accept, "text/html") || strings.Contains(accept, "text/event-stream") {
				req.Header.Set("Accept-Encoding", "identity")
			} else {
				req.Header.Set("Accept-Encoding", "gzip")
			}
		}

		// Rewrite HTML so all assets route through the proxy.
		// opencode SPA emits absolute paths (/assets/*.js, /favicon*,
		// /site.webmanifest, etc.) which <base> does NOT affect.
		// We rewrite every src="/…" and href="/…" to include the
		// proxy prefix, then inject <base> for the remaining
		// root-relative paths (API calls, client-side routes).
		proxyPrefix := "/__opencode/" + id
		baseTag := "<base href=\"" + proxyPrefix + "/\">"
		proxy.ModifyResponse = func(resp *http.Response) error {
			ct := resp.Header.Get("Content-Type")
			if strings.Contains(ct, "text/html") {
				missing := fixProxyHTML(resp, proxyPrefix, baseTag, worktree)
				tracker.SetCSPAnchorMissing(id, missing)
			}
			return nil
		}

		proxy.ErrorHandler = func(w http.ResponseWriter, req *http.Request, err error) {
			writeJSON(w, http.StatusBadGateway, map[string]string{
				"error": "opencode server unreachable",
			})
		}

		proxy.ServeHTTP(w, r)
	})
}

// fixProxyHTML rewrites absolute asset paths in the HTML so they route
// through the reverse proxy, then injects the <base> tag. The <base> tag
// alone only helps root-relative URLs — opencode emits absolute paths
// (src="/assets/…", href="/favicon…", etc.) that bypass <base>.
func fixProxyHTML(resp *http.Response, proxyPrefix, baseTag, worktree string) (cspAnchorMissing bool) {
	// Safety net: if upstream still served a compressed HTML response (e.g.
	// an XHR fetch of HTML whose Accept: */* negotiated gzip), do not splice
	// the injection into the compressed body — pass it through untouched.
	// Navigation requests are forced to identity in the Director, so the
	// normal page load still gets the injection.
	if enc := resp.Header.Get("Content-Encoding"); enc != "" && enc != "identity" {
		return
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return
	}

	// Rewrite root-relative asset attributes (src/href/action/poster) so
	// the browser never issues a wrong first request for them. regex-based
	// (idempotent, attribute whitelist — see rewriteRootAttrs), which covers
	// more attributes than a naive src="/…" href="/…" string replace and
	// does not touch data-src / xlink:href.
	body = rewriteRootAttrs(body, proxyPrefix)

	// Inject a single inline script (right after <head>) that adapts the SPA
	// to the proxy and enforces the single-worktree view (WORKTREE-ISOLATION.md
	// §4.6): strip the proxy prefix from the URL, set defaultServerUrl, collapse
	// the localStorage server list to a single server, DISABLE cross-worktree
	// switch entries (visible but non-interactive, so opencode keeps its
	// cross-directory capability while the UI discourages accidental switches),
	// and intercept fetch/EventSource/XHR as defense-in-depth.
	worktreeB64 := base64.RawURLEncoding.EncodeToString([]byte(worktree))
	inject := buildInjectScript(proxyPrefix, worktreeB64, worktree)
	injectScript := "<script>" + inject + "</script>"
	body = bytes.Replace(body, []byte("<head>"), []byte("<head>"+baseTag+injectScript), 1)

	// Patch CSP to allow the injected inline script. Per CSP spec the hash
	// covers the script content (between tags), not the <script> wrapper.
	if csp := resp.Header.Get("Content-Security-Policy"); csp != "" {
		const anchor = "'wasm-unsafe-eval'"
		if !strings.Contains(csp, anchor) {
			// CSP structure drifted: the hash cannot be appended safely, so
			// the injected script will likely be blocked. Flag it for the
			// frontend instead of silently losing the single-worktree hiding.
			cspAnchorMissing = true
		} else {
			h := sha256.Sum256([]byte(inject))
			hashB64 := base64.StdEncoding.EncodeToString(h[:])
			csp = strings.Replace(csp, anchor, anchor+" 'sha256-"+hashB64+"'", 1)
		}
		resp.Header.Set("Content-Security-Policy", csp)
	}

	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	resp.Header.Set("Content-Length", fmt.Sprintf("%d", len(body)))
	return cspAnchorMissing
}

// buildInjectScript builds the inline script injected into every HTML
// navigation response. It is a single IIFE so the CSP needs only one hash.
// proxyPrefix is the mount path (e.g. /__opencode/<id>); worktreeB64 is the
// base64url-encoded worktree path, used to match opencode's data-project
// attribute (opencode's base64Encode == Go base64.RawURLEncoding).
//
// Cross-worktree switch entries (project list, Open project button,
// project-switch menu) are DISABLED rather than hidden: they stay visible so
// the user can see opencode's other projects, but pointer events are blocked
// and the entries are greyed out (aria-disabled). opencode's own
// cross-directory capability (agent cd, session history across worktrees) is
// untouched — the proxy only observes the request directory and surfaces
// out-of-scope state via the ScopeTracker.
func buildInjectScript(proxyPrefix, worktreeB64, worktree string) string {
	// jsQuote produces a JS string literal that is also safe to splice into
	// an HTML <script> tag: strconv.Quote escapes quotes/backslashes/control
	// chars, and `<` becomes \u003c so a worktree path can never break out of
	// the script element (security: script-tag breakout via </script>).
	jsQuote := func(s string) string {
		return strings.ReplaceAll(strconv.Quote(s), "<", `\u003c`)
	}
	dn := jsQuote(filepath.Base(worktree)) // server displayName literal (same escaping as p/wt/wtp)
	return fmt.Sprintf(`(function(){
var p=%s,wt=%s,wtp=%s,dn=%s;
var a=location.pathname.slice(p.length);
if(a)history.replaceState(null,'',a);
// Instance-scoped server store: every opencode-web instance iframe shares
// this origin (the /__opencode/<id> prefix is only a path), so the raw
// 'opencode.global.dat:server' key would be shared across instances too —
// two instances would overwrite each other's project preseed (last writer
// wins) and the losing instance's home page would show the winner's
// project. Redirect that ONE key to an instance-unique key so each instance
// keeps its own list/projects/lastProject while still presenting a single
// server (bare origin, merged with entry.tsx's canonical server below).
var sk='opencode.global.dat:server';
var ski=sk+p;
try{
  var gs=localStorage.getItem, ss=localStorage.setItem, rs=localStorage.removeItem;
  localStorage.getItem=function(k){return gs.call(this,k===sk?ski:k)};
  localStorage.setItem=function(k,v){return ss.call(this,k===sk?ski:k,v)};
  localStorage.removeItem=function(k){return rs.call(this,k===sk?ski:k)};
}catch(_){}
// Single-server mode: the persisted server entry must use the bare origin
// (same key as opencode's own canonical server from entry.tsx), so
// resolveServerList merges them into one server and the home page renders
// the single-server layout exactly like a native opencode web launch.
// The SDK then requests against the bare origin and the r() rewrite below
// re-attaches the /__opencode/[id] prefix (URL objects + root-relative
// paths are covered). defaultServerUrl must also be the origin, otherwise
// state.active points at a key absent from the merged server list and the
// project preseed (scoped under the canonical "local" key) is never read.
try{localStorage.setItem('opencode.settings.dat:defaultServerUrl',location.origin)}catch(_){}
var sn=false,se='';
try{
  var sr=localStorage.getItem(sk);
  var sd=sr?JSON.parse(sr):{};
  if(!sd||typeof sd!=='object'||Array.isArray(sd))throw new Error('server store is not an object');
  var ch=false,i,ent;
  // Server list: exactly ONE entry, the bare origin, on EVERY load. An entry
  // that already points at this origin is kept as-is (its password/authToken
  // survive), even when it is not first; anything else in the list is dropped.
  var ls=Array.isArray(sd.list)?sd.list:[];
  if(!Array.isArray(sd.list)){sd.list=ls;ch=true;}
  var keep=null;
  for(i=0;i<ls.length;i++){ent=ls[i];if(ent&&ent.http&&ent.http.url===location.origin){keep=ent;break;}}
  if(!keep){keep={type:"http",http:{url:location.origin},displayName:dn};}
  if(ls.length!==1||ls[0]!==keep){sd.list=[keep];ch=true;}
  if(!sd.projects||typeof sd.projects!=='object'){sd.projects={};ch=true;}
  // Legacy migration input (v2.2.7 ServerState.projects): normalize the local
  // scope to the CURRENT worktree on every load, not only when it is missing
  // or empty — v2 only reads this list once, maps its directories to project
  // IDs via its own migration, then deletes it, so any foreign directory left
  // here (or in usedProjectIDs/lastProjectID) shows up as a switchable project.
  var pj=sd.projects['local'];
  if(!(Array.isArray(pj)&&pj.length===1&&pj[0]&&pj[0].worktree===wtp&&pj[0].expanded===true)){sd.projects['local']=[{worktree:wtp,expanded:true}];ch=true;}
  // v2 presentation state: drop the used/last project residue so upstream's
  // migration above re-maps the single current directory to the current
  // project ID. We never invent or guess a project ID ourselves.
  var hu=sd.usedProjectIDs&&typeof sd.usedProjectIDs==='object';
  var hl=sd.lastProjectID&&typeof sd.lastProjectID==='object';
  if(hu||hl){
    if(hu){var up=sd.usedProjectIDs['local'];if(!(Array.isArray(up)&&up.length===0)){sd.usedProjectIDs['local']=[];ch=true;}}
    if(hl&&Object.prototype.hasOwnProperty.call(sd.lastProjectID,'local')){delete sd.lastProjectID['local'];ch=true;}
  }
  if(ch)localStorage.setItem(sk,JSON.stringify(sd));
  sn=true;
}catch(e){sn=false;se=String(e&&e.message||e)}
// Normalization status marker: a failed read/parse/write must never look like
// success. runL3 reads window.__mwOcStoreNorm on every poll and refuses an
// 'ok' verdict unless ok===true AND worktree===wtp — the single data-layer
// proof that what the v2 home page renders was seeded from THIS instance's
// current worktree (v2 has no [data-project] identity anchor to check).
try{window.__mwOcStoreNorm={ok:sn,error:se,worktree:sn?wtp:''};}catch(_){}
var o=location.origin,pl=o.length;
function r(u){if(typeof u!=='string')return u;if(u.indexOf(p)!==-1)return u;if(u.startsWith(o+'/'))return o+p+u.slice(pl);if(u.charAt(0)==='/'&&u.charAt(1)!=='/')return o+p+u;var lo='http://127.0.0.1';if(u.startsWith(lo)){var c=u.indexOf(':',lo.length);if(c===-1)return u;var s=u.indexOf('/',c);if(s===-1)s=u.length;return o+p+u.slice(s)}var wss=u.slice(0,2)==='ws';if(wss||u.slice(0,3)==='wss'){var h=u.indexOf('/',7);if(h===-1)return u;return u.slice(0,h)+p+u.slice(h)}return u}
function ri(i){if(typeof i==='string')return r(i);if(i&&i.url){var n=r(i.url);if(n!==i.url){try{var q=new Request(n,{method:i.method,headers:i.headers,body:i.body,duplex:'half',cache:i.cache,credentials:i.credentials,integrity:i.integrity,keepalive:i.keepalive,mode:i.mode,redirect:i.redirect,referrer:i.referrer,referrerPolicy:i.referrerPolicy,signal:i.signal});if(i.timeout!==undefined)q.timeout=i.timeout;return q}catch(e){try{console.warn('[mw-oc] request rewrite failed, forwarding original request:',e)}catch(_2){}}}}if(i&&i.href&&typeof i.href==='string'){var h=r(i.href);if(h!==i.href)return new URL(h)}return i}
var OR=window.Request;
if(OR){
  // Rewrite at construction time: the SDK builds every request with
  // new Request(url, init). Prefixing the URL here means the request
  // object the SDK later hands to fetch() already carries the instance
  // prefix, so ri() below returns it unchanged — no Request rebuild, no
  // body/duplex round-trip. This matches the pre-single-server path
  // exactly (which worked on every browser, including Safari's stricter
  // ReadableStream handling). The ri() rebuild stays as a fallback for
  // any code that still constructs requests with a bare-origin string.
  // Covered URL shapes: string, URL object (href), Request copy
  // construction (url). Any other shape falls through to new OR(u,init)
  // un-prefixed — extend this list if the SDK ever changes how it builds
  // requests; do NOT move prefixing back into fetch() (Safari stream
  // upload regression, see FOLLOWUPS.md).
  window.Request=function(u,init){
    try{
      if(typeof u==='string')return new OR(r(u),init);
      if(u&&u.href&&typeof u.href==='string')return new OR(r(u.href),init);
      if(u&&u.url&&typeof u.url==='string')return new OR(r(u.url),init==null?u:init);
    }catch(_){}
    return new OR(u,init);
  };
  window.Request.prototype=OR.prototype;
}
var of=fetch;window.fetch=function(i,ni){return of.call(this,ri(i),ni)};
var OE=EventSource;window.EventSource=function(u,opts){return new OE(r(u),opts)};window.EventSource.prototype=OE.prototype;
var hp=Object.prototype.hasOwnProperty;for(var k in OE){if(hp.call(OE,k))try{window.EventSource[k]=OE[k]}catch(_){}}
var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){return xo.call(this,m,r(u))};
var OW=Worker;window.Worker=function(u,opts){return new OW(r(u),opts)};window.Worker.prototype=OW.prototype;
var nb=navigator.sendBeacon;if(typeof nb==='function'){navigator.sendBeacon=function(u,d){return nb.call(navigator,r(u),d)}}
var WS=window.WebSocket;if(WS){window.WebSocket=function(u,prot){return new WS(r(u),prot)};window.WebSocket.prototype=WS.prototype;}
function disable(el){if(!el)return;try{el.style.setProperty('pointer-events','none','important');el.style.setProperty('opacity','0.45','important');el.setAttribute('aria-disabled','true');}catch(_){}}
function foreign(el){var d=el.getAttribute?el.getAttribute('data-project'):null;return !!d&&d!==wt;}
// v2.2.7 dropped the [data-project] identity anchor (plan §2.4) and added two
// new ways to open another directory: the home column's add-project button and
// the add-project row inside home-projects-dropdown. Both get the SAME
// disable() rule (visible but inert), matched by data-action only — never by
// display name or data-project-name. qsel keeps the scan scoped to a subtree
// so a portal rendered outside the home aside is still covered.
function isAddEntry(el){var a=null;try{a=el.getAttribute?el.getAttribute('data-action'):null}catch(_){}return a==='home-add-project'||a==='home-add-project-row';}
// An add-project entry is only unreachable while the node HOSTING it is inert
// as well: pointer-events is inherited, so an inert host keeps an entry that
// upstream re-renders (a dropdown portal appearing after load) unreachable,
// and aria-disabled on the host is the observable anchor of that state. The
// current project's own [data-project] anchor is exempt — the guard may never
// grey out the working session column — and the host walk stops at the page
// landmarks (html/body/main/nav/header/footer, max 8 steps) so it can never
// disable the page or its top-level layout regions.
function hostsAddEntry(el){return !!el&&!!el.querySelectorAll&&(qsel(el,'[data-action="home-add-project"]').length>0||qsel(el,'[data-action="home-add-project-row"]').length>0)}
// hostsCurrentRow is the v2-safe half of that exemption. v2.2.7 renders the
// add-project row INSIDE the same scroll/dropdown/portal container as
// home-project-row and offers no [data-project] to hide behind, so containment
// of the project row is the only observable proof that a container belongs to
// the current project view — greying such a container takes the CURRENT
// project offline instead of protecting the guard.
function hostsCurrentRow(el){return !!el&&!!el.querySelectorAll&&qsel(el,'[data-component="home-project-row"]').length>0}
// inertNode reads back what disable() leaves behind (aria-disabled, or an
// inline pointer-events:none) through the DOM APIs a browser really offers.
function inertNode(el){if(!el)return false;var a=null;try{a=el.getAttribute?el.getAttribute('aria-disabled'):null}catch(_){}if(a==='true')return true;var pe='';try{pe=el.style&&el.style.getPropertyValue?el.style.getPropertyValue('pointer-events'):''}catch(_){}if(pe==='none')return true;try{if(!pe&&el.style&&el.style.pointerEvents==='none')pe='none'}catch(_){}return pe==='none'}
// currentRowCollateral counts greyed nodes on the current project row and its
// host chain (row → scroll → dropdown/portal, max 8 steps, stopping at page
// landmarks). It is the R2-F2 anti-false-green anchor: v2 has no
// [data-project], so without this check a collateral host-grey still verified
// as ok.
function currentRowCollateral(){var rows=qsel(document,'[data-component="home-project-row"]'),n=null,i,hits=0;for(i=0;i<rows.length;i++){n=rows[i];if(inertNode(n))hits++;for(var j=0;j<8&&(n=n.parentElement);j++){if(isRegion(n))break;if(inertNode(n))hits++}}return hits}
function currentAnchor(el){try{return !!el&&!!el.getAttribute&&el.getAttribute('data-project')===wt}catch(_){return false}}
function isRegion(el){var t='';try{t=(el&&el.tagName||'').toLowerCase()}catch(_){}return t==='html'||t==='body'||t==='main'||t==='nav'||t==='header'||t==='footer'||el===document.documentElement}
function disableHosts(el){var cur=el?el.parentElement:null,i;for(i=0;i<8&&cur&&!isRegion(cur);i++){if(!currentAnchor(cur)&&!hostsCurrentRow(cur))disable(cur);cur=cur.parentElement}}
function disableSelf(el){if(!el||el.nodeType!==1||!el.getAttribute||isRegion(el))return;if((isAddEntry(el)||hostsAddEntry(el))&&!hostsCurrentRow(el))disable(el);var t='';try{t=(el.tagName||'').toLowerCase()}catch(_){}if(t==='button'&&el.getAttribute('aria-label')==='Open project')disable(el);}
function qsel(root,sel){var out=[],i,els;try{els=(root&&root.querySelectorAll)?root.querySelectorAll(sel):null;if(!els)return out;for(i=0;i<els.length;i++)out.push(els[i])}catch(_){}return out;}
function filter(root){
  if(!root||!root.querySelectorAll)return;
  var i,els;
  if(wt){els=root.querySelectorAll('[data-project]');for(i=0;i<els.length;i++){if(foreign(els[i]))disable(els[i]);}}
  els=root.querySelectorAll('button[aria-label="Open project"]');for(i=0;i<els.length;i++)disable(els[i]);
  els=qsel(root,'[data-action="home-add-project"]');for(i=0;i<els.length;i++){disable(els[i]);disableHosts(els[i]);}
  els=qsel(root,'[data-action="home-add-project-row"]');for(i=0;i<els.length;i++){disable(els[i]);disableHosts(els[i]);}
  // Same rule for the statically rendered v2 dropdown container: whichever
  // shape the entry takes, the surface hosting it is inert from the first
  // scan, not only after a mutation fires — unless that same surface also
  // hosts the current project row (R2-F2 exemption, shared with disableHosts).
  els=qsel(root,'[data-component="home-projects-dropdown"]');for(i=0;i<els.length;i++){if(hostsAddEntry(els[i])&&!hostsCurrentRow(els[i]))disable(els[i]);}
}
// The add-project rules are also static CSS: a portal node that appears after
// the last poll is inert from the moment it renders, without relying on
// aside:has(...) — which cannot reach content rendered outside the aside.
var st=document.createElement('style');st.textContent='aside:has([data-slot="home-projects-scroll"]){pointer-events:none!important;opacity:.45!important}[data-action="project-switch"]:not([data-project="'+wt+'"]){pointer-events:none!important;opacity:.45!important}[data-action="home-add-project"],[data-action="home-add-project-row"]{pointer-events:none!important;opacity:.45!important}';(document.head||document.documentElement).appendChild(st);
function run(){filter(document);}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',run);}else{run();}
var mo=new MutationObserver(function(muts){
  for(var i=0;i<muts.length;i++){
    var ns=muts[i].addedNodes;
    for(var j=0;j<ns.length;j++){
      var n=ns[j];
      if(n&&n.nodeType===1){
        disableSelf(n);
        if(n.getAttribute&&n.getAttribute('data-project')&&foreign(n))disable(n);
        if(n.querySelectorAll)filter(n);
      }
    }
  }
});
function obs(){if(document.documentElement)mo.observe(document.documentElement,{childList:true,subtree:true});}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',obs);}else{obs();}
function report(status,detail){try{parent.postMessage({type:'mw-oc/hidden-report',status:status,detail:detail},'*');}catch(_){}}
// L2 classifies the rendered structure instead of accepting any generic
// anchor. v1 keeps the project identity in the DOM ([data-project]); v2.2.7
// moved it into the store, so home-project-row / home-add-project-row /
// home-projects-dropdown are the only structural anchors it offers. A bare
// home-session-search proves only that the page shell exists — on its own it
// never unlocks the hiding verdict (plan §2.4 / §D3).
function q1(sel){var e=null;try{e=document.querySelector(sel)}catch(_){}return e}
function structure(){
  if(document.querySelectorAll('[data-project]').length>0||q1('[data-component="sidebar-rail"]')||q1('[data-action="project-switch"]'))return 'v1';
  if(q1('[data-component="home-project-row"]')||q1('[data-action="home-add-project-row"]')||q1('[data-component="home-projects-dropdown"]'))return 'v2';
  return '';
}
function enabledCount(els){var n=0;for(var i=0;i<els.length;i++){if(els[i].getAttribute&&els[i].getAttribute('aria-disabled')!=='true')n++}return n}
// verify checks what can actually be proven in this structure. Project
// identity is NEVER inferred from a visible name, a row count or
// data-project-name: in v2 the rows can only descend from the store this
// instance normalized (marker checked by the caller), and what L3 measures is
// that every known switch/add entry is inert. 'ok' therefore means "the
// mis-click guard is verified", not "foreign projects are unreachable".
function verify(kind){
  var i,el,d,els=document.querySelectorAll('[data-project]');
  var foreignEnabled=0,currentDisabled=0,emptyValue=0;
  for(i=0;i<els.length;i++){
    el=els[i];d=el.getAttribute('data-project');
    if(d===null||d===''){emptyValue++;continue;}
    if(d!==wt){if(el.getAttribute('aria-disabled')!=='true')foreignEnabled++}
    else if(el.getAttribute('aria-disabled')==='true')currentDisabled++;
  }
  if(emptyValue>0)return{state:'fail',status:'structure-changed',detail:'unverifiable project identity in '+kind+' DOM: '+emptyValue+' [data-project] anchor(s) carry an empty value'};
  var addCols=qsel(document,'[data-action="home-add-project"]');
  var addRows=qsel(document,'[data-action="home-add-project-row"]');
  var addFound=addCols.length+addRows.length;
  var addEnabled=enabledCount(addCols)+enabledCount(addRows);
  var openEnabled=enabledCount(document.querySelectorAll('button[aria-label="Open project"]'));
  if(kind==='v2'){
    if(document.querySelectorAll('[data-component="home-project-row"]').length===0)return{state:'pending',detail:'v2 project list not rendered yet (no [data-component="home-project-row"]) - data still loading, an empty list is not proof'};
    if(addFound===0)return{state:'pending',detail:'no v2 add-project entry in the DOM ([data-action="home-add-project"] / [data-action="home-add-project-row"]) - the guard cannot be verified'};
  }
  // R2-F2: in v2 the current project row is the only proof that the current
  // project stayed reachable. If it — or any host container up the chain — is
  // greyed, the guard disarmed the working project instead of the cross
  // entry, so the round must not verify as ok.
  var collateral=kind==='v2'?currentRowCollateral():0;
  if(addEnabled>0||openEnabled>0||foreignEnabled>0||currentDisabled>0||collateral>0){
    var msg=JSON.stringify({structure:kind,addProjectEnabled:addEnabled,addProjectFound:addFound,openProjectEnabled:openEnabled,foreignEnabled:foreignEnabled,currentDisabled:currentDisabled>0,currentRowHostInert:collateral});
    if(collateral>0)msg='current project row [data-component="home-project-row"] or one of its dropdown/portal hosts is greyed out (collateral damage on the current project) - '+msg;
    return{state:'fail',status:'disable-failed',detail:msg};
  }
  return{state:'ok',detail:kind+' verified: store normalized to the current worktree (window.__mwOcStoreNorm), add-project entries disabled ('+addFound+'), no enabled switch/add entry left in the DOM; mis-click guard only, not hard isolation'};
}
var checks=0,maxChecks=20,graceChecks=6,l2=null,stable=0;
function finish(status,detail){if(l2){clearInterval(l2);l2=null}report(status,detail)}
function tick(){
  checks++;
  // Without a verified current-only store nothing rendered below is provable,
  // so a failed normalization ends the round immediately as non-ok.
  var sm=window.__mwOcStoreNorm;
  if(!sm||sm.ok!==true||sm.worktree!==wtp){finish('store-normalization-failed','instance store not normalized to the current worktree, project entries unverifiable: '+String((sm&&sm.error)||'missing window.__mwOcStoreNorm marker'));return;}
  var kind=structure();
  if(!kind){
    // Nothing identifiable rendered YET. A real v2 home mounts its project
    // anchors after the shell (reviewer probe: the v2 list appeared at
    // 2500ms), so failing closed on the first poll produced a reachable false
    // red that the frontend keeps on screen without re-checking. Plan
    // README §D3 requires bounded polling while data is still loading, so the
    // unrecognised state is tolerated for graceChecks polls (≈3s) and only
    // then reported non-ok — still inside the committed fail-closed window.
    // Only generic anchors like home-session-search prove nothing, so the
    // detail still names every v1 and v2 anchor that stayed missing; a
    // recognised structure that never converges keeps maxChecks (20×500ms).
    if(checks>=graceChecks)finish('structure-changed','unrecognised structure: only generic anchors (home-session-search) - no v1 verifiable [data-project] project anchor (sidebar-rail/project-switch) and no v2 anchor (home-project-row/home-add-project-row/home-projects-dropdown) in DOM after '+graceChecks+' polls ('+(graceChecks/2)+'s of bounded polling, poll '+checks+')');
    return;
  }
  var v=verify(kind);
  if(v.state==='pending'){
    if(checks>=maxChecks)finish('structure-changed',kind+' structure recognised but its invariants stayed unverified after '+(maxChecks/2)+'s - '+v.detail);
    return;
  }
  if(v.state==='fail'){finish(v.status,v.detail);return;}
  // One clean pass is not proof: re-verify on the next poll so a list that
  // only looks complete (or a portal that re-enables an entry) cannot slip an
  // ok through.
  if(stable<1){stable++;return}
  finish('ok',v.detail);
}
// L2 starts on the same readyState gate as run() and obs(): the polling
// budget belongs to the rendered document, not to the inline script's own
// evaluation time (an interval started there burns the grace window while the
// page is still parsing and turns a loading shell into a false red).
function startL2(){if(!l2)l2=setInterval(tick,500);}
if(document.readyState==='loading'){document.addEventListener('DOMContentLoaded',startL2);}else{startL2();}
})();`, jsQuote(proxyPrefix), jsQuote(worktreeB64), jsQuote(worktree), dn)
}

// rewriteTagRe/rewriteAttrRe match a root-relative URL inside an HTML tag
// attribute. Anchored on "<tag … " plus a whitespace/quote before the
// attribute name ([\s"']), so data-src / xlink:href are NOT matched, and
// property-style JS assignments (`el.src="/x"`) are NOT matched (no
// whitespace/quote before "src"). Idempotent: protocol-relative URLs and
// values already carrying the mount prefix are left untouched.
var (
	rewriteTagRe  = regexp.MustCompile(`(?i)<[a-zA-Z][^>]*>`)
	rewriteAttrRe = regexp.MustCompile(`(?i)([\s"'](?:src|href|action|poster)\s*=\s*["']?)(/[^"'>\s]*)`)
)

// rewriteRootAttrs prefixes every root-relative src/href/action/poster value
// with mount (e.g. /__opencode/abc123). Each whole tag is extracted first,
// then all matching attributes inside it are rewritten, so a tag with several
// rewriteable attributes (<video src=… poster=…>) is fully covered.
func rewriteRootAttrs(html []byte, mount string) []byte {
	if len(html) == 0 || mount == "" {
		return html
	}
	return rewriteTagRe.ReplaceAllFunc(html, func(tag []byte) []byte {
		return rewriteAttrRe.ReplaceAllFunc(tag, func(m []byte) []byte {
			sub := rewriteAttrRe.FindSubmatch(m)
			if len(sub) != 3 {
				return m
			}
			path := sub[2]
			if bytes.HasPrefix(path, []byte("//")) || bytes.HasPrefix(path, []byte(mount)) {
				return m // protocol-relative or already prefixed
			}
			out := make([]byte, 0, len(sub[1])+len(mount)+len(path))
			out = append(out, sub[1]...)
			out = append(out, mount...)
			out = append(out, path...)
			return out
		})
	})
}

// readBlob parses the per-kind blob persisted by the opencode-web
// driver (host/port/worktree) from the instance record.
func readBlob(raw json.RawMessage) (host, port, worktree string) {
	if len(raw) == 0 {
		return
	}
	var b struct {
		Host        string `json:"host"`
		Port        string `json:"port"`
		WorktreeAbs string `json:"worktree_abs"`
	}
	if json.Unmarshal(raw, &b) == nil {
		host = b.Host
		port = b.Port
		worktree = b.WorktreeAbs
	}
	return
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// proxyLogger returns the framework Manager's logger so the proxy
// can write per-request access lines. NewManager defaults to
// io.Discard, so production runs stay quiet unless the operator wires
// a real logger into the Manager.
func proxyLogger(m *framework.Manager) *log.Logger {
	if m == nil {
		return nil
	}
	return m.Logger
}
