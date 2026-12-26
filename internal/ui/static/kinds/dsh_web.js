// DshWebRenderer — manages the iframes + ready-wait polling for
// dsh-web instances (the DeepSeek Harness web UI, embedded via a
// per-instance dedicated origin — PLAN.md "embed form" section).
//
// Behaviour (mirrors OpencodeWebRenderer):
//   - activate() shows #dsh-panel and hides the PTY terminal container.
//   - Polls /api/instances/dsh?id=... every 500ms for the iframe src
//     (the per-instance reverse-proxy origin) until the backend reports
//     it ready — the backend ready timeout alone decides startup
//     failure. While empty, a "starting…" placeholder covers the panel;
//     once navigated, frame loading tracks the iframe document only.
//   - Each instance keeps its own iframe (per-instance keep-alive:
//     switching tabs only hides/shows frames — the loaded page state
//     survives). Stopped instances release their frame.
//   - Scope monitoring: polls /api/instances/dsh/scope?id=... every
//     ~1.5s and renders a persistent warning bar ABOVE the iframe when
//     the instance has navigated away from its worktree (record-only —
//     the request is never blocked, PLAN.md "workspace restriction"
//     section). The same
//     response carries foreign_active_sessions (shared-pool sessions
//     actively written by another dsh process — opening them can
//     corrupt their log, dsh single-writer boundary) and the bar warns
//     about those too. Priority: remote-incapable > remote-auth-missing
//     > restriction effectiveness (version/overlay) > foreign active
//     sessions > out-of-scope.
//   - Remote access (issue #72): the SPA syncs its session/workspace
//     lists over WebSocket, which fails on remote networks for dsh
//     without the remote bridge. Instances whose dsh reports
//     remote_capable (>= min_remote_version) carry the bridge, so
//     issue #72 is solved for them and they render unmasked remotely.
//     Only a remote-incapable dsh (remote_capable === false) gets the
//     English warning bar ABOVE the iframe and the whole frame area
//     masked (gray overlay, _updateRemoteMask) — the embed is unusable
//     remotely and the mask makes that explicit.
//   - Advisory warnings: version_supported=false (dsh outside the
//     supported range) or overlay_verified=false (the restrict overlay
//     rows were not confirmed by the spawn-time --dump-config check)
//     surface the "isolation may not be effective" danger bar.
//   - Missing-dependency dialog: when the instance is failed and the
//     info endpoint reports missing_dsh, a dialog offers three options:
//     npx launch / install now / cancel (PLAN.md "missing dependency"
//     section).
//   - Remote mode: the browser session credential is an HttpOnly lease
//     cookie (page JS can never read it) and login flows carry no
//     ?token= in the address bar (T25 strips it at load), so the SERVER
//     appends ?token= to iframe_src itself when the proxy's token gate is
//     on (handleInstanceDshInfo) — the embed is a dedicated origin and its
//     first navigation must carry the token.
//     The proxy validates it, syncs the HttpOnly cookie on its own
//     origin, and 302-redirects to a token-free URL, so the embedded
//     document never keeps the token in its location.search. The
//     renderer only detects a server-tokenized src (no double-append) and
//     warns when a remote page ends up with a token-less src — it never
//     reads a token out of the address bar (T24 disposed that dead
//     fallback). Locally the iframe is never token-bearing (loopback
//     clients bypass the gate).

// Unified main-panel ring icon family (2026-12-24 owner revision,
// docs/plans/fix-issue167/design/status-icon-family.png): every icon uses
// the same 36px box and 40 viewBox ring (r=16.25, stroke-width 3.6) and
// currentColor stroke with no background box. Only spinner carries a
// rotating class (paused under prefers-reduced-motion).
const DSH_STATUS_ICON_SVG = {
    spinner: '<svg class="web-ring-spin" viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round"><path d="M20 3.75 A16.25 16.25 0 1 1 3.75 20"/></svg>',
    stopping: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><rect x="15" y="15" width="10" height="10" rx="1.2" fill="currentColor" stroke="none"/></svg>',
    stopped: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/></svg>',
    failed: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><path d="M13.5 13.5 L26.5 26.5 M26.5 13.5 L13.5 26.5"/></svg>',
    exited: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><path d="M12.5 20 H27.5 M22.5 14.5 L28 20 L22.5 25.5"/></svg>',
    unhealthy: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><path d="M20 11.5 V20.5 M20 24.5 V25.5"/></svg>',
};

class DshWebRenderer {
    constructor() {
        this._frames = new Map(); // instance id → iframe element
        this._currentFrame = null;
        // instance id → last status syncStatus() observed, so the
        // poll-driven self-heal (issue #120) tears the panel down only
        // on ENTRY into the terminal bucket — see syncStatus().
        this._syncPrevStatus = new Map();
        this._missingRecoveryChecked = new Set();
        this._missingActionInFlight = false;
        this._missingOpToken = 0;
        // Issue #167 T24: per-instance iframe navigation session.
        // {id, navigationGeneration, state: idle|loading|ready|error}.
        // frameState describes only the current iframe document; it is
        // never a process-health verdict (PLAN §4.3/§4.5).
        this._navSessions = new Map();
        // iframe element -> {load, error} handler pair bound to one
        // navigation generation, so a Reload can retire the old pair.
        this._frameNavHandlers = new Map();
        // instance id -> timer id for the long-loading Reload hint.
        this._frameLoadingTimers = new Map();
    }

    // Shared seven-state presentation (index.html T21) when present;
    // null in hosts that load this renderer without the inline script.
    _presentationFor(inst) {
        return (typeof window !== 'undefined' && typeof window.lifecyclePresentation === 'function' && inst)
            ? window.lifecyclePresentation(inst) : null;
    }
    _isTerminalStatus(status) {
        return typeof window.isInstanceTerminalStatus === 'function'
            ? window.isInstanceTerminalStatus(status)
            : !(status === 'running' || status === 'unhealthy' || status === 'starting' || status === 'stopping');
    }
    _navSessionFor(id) {
        if (!this._navSessions.has(id)) {
            this._navSessions.set(id, { id, navigationGeneration: 0, state: 'idle' });
        }
        return this._navSessions.get(id);
    }
    _navStateFor(id) {
        const session = this._navSessions.get(id);
        return session ? session.state : 'idle';
    }
    _clearFrameLoadingTimer(id) {
        const timerID = this._frameLoadingTimers.get(id);
        if (timerID !== undefined) {
            clearTimeout(timerID);
            this._frameLoadingTimers.delete(id);
        }
    }
    _removeFrameNavHandlers(frame) {
        const handlers = this._frameNavHandlers.get(frame);
        if (!handlers) return;
        if (typeof frame.removeEventListener === 'function') {
            frame.removeEventListener('load', handlers.load);
            frame.removeEventListener('error', handlers.error);
        }
        this._frameNavHandlers.delete(frame);
    }
    // Start a new navigation generation for `id`: reset to loading
    // synchronously BEFORE `navigate` assigns the new src, bind fresh
    // load/error handlers that only accept this generation for this
    // exact frame element, and arm the long-loading Reload hint.
    // ready/error only ever reflect this generation's document.
    _beginNavigation(id, frame, panel, navigate) {
        if (!frame) return;
        const session = this._navSessionFor(id);
        session.navigationGeneration += 1;
        session.state = 'loading';
        session.longLoading = false;
        const generation = session.navigationGeneration;
        frame.dataset.frameState = 'loading';
        this._removeFrameNavHandlers(frame);
        const onLoad = () => {
            if (session.navigationGeneration !== generation) return;
            if (this._navSessions.get(id) !== session) return;
            if (this._frames.get(id) !== frame || !frame.isConnected) return;
            session.state = 'ready';
            session.longLoading = false;
            frame.dataset.frameState = 'ready';
            this._clearFrameLoadingTimer(id);
            // A background instance's load only updates its own nav state:
            // frame visibility and the shared loading overlay belong to
            // the currently active instance.
            if (window.state && window.state.activeInst === id && this._currentFrame === frame) {
                frame.hidden = false;
                if (panel) this._hideLoading(panel);
                if (typeof window.renderInstanceStatusPanel === 'function') window.renderInstanceStatusPanel();
            }
        };
        const onError = () => {
            if (session.navigationGeneration !== generation) return;
            if (this._navSessions.get(id) !== session) return;
            if (this._frames.get(id) !== frame || !frame.isConnected) return;
            session.state = 'error';
            session.longLoading = false;
            frame.dataset.frameState = 'error';
            this._clearFrameLoadingTimer(id);
            if (window.state && window.state.activeInst === id && this._currentFrame === frame && panel) {
                this._showLoading(panel, {
                    title: 'Interface failed to load',
                    lines: ['instance:  ' + id, 'The embedded interface reported a load error.'],
                    showReload: true, reloadId: id, icon: 'none',
                });
                const failedLive = (window.state.instances || []).find((entry) => entry && entry.id === id);
                if (failedLive && this._presentationFor(failedLive)) this._showPresentationLoading(panel, failedLive);
            }
        };
        if (typeof frame.addEventListener === 'function') {
            frame.addEventListener('load', onLoad);
            frame.addEventListener('error', onError);
        }
        this._frameNavHandlers.set(frame, { load: onLoad, error: onError });
        if (panel) {
            this._showLoading(panel, {
                title: 'Loading interface…',
                lines: ['instance:  ' + id],
                showReload: false, reloadId: id, icon: 'spinner',
            });
        }
        this._clearFrameLoadingTimer(id);
        this._frameLoadingTimers.set(id, setTimeout(() => {
            this._frameLoadingTimers.delete(id);
            if (session.state === 'loading' && session.navigationGeneration === generation && this._frames.get(id) === frame && frame.isConnected && panel) {
                session.longLoading = true;
                if (typeof window !== 'undefined' && typeof window.renderInstanceStatusPanel === 'function' && window.state && window.state.activeInst === id) {
                    // Route through shared presentation so subsequent 500ms/2s ticks preserve this exact state.
                    window.renderInstanceStatusPanel();
                } else {
                    this._showLoading(panel, {
                        title: 'Loading interface…',
                        lines: ['instance:  ' + id, 'The interface is taking a long time to load.'],
                        showReload: true, reloadId: id, icon: 'spinner',
                    });
                }
            }
        }, 5000));
        if (typeof navigate === 'function') navigate();
        // Shared single-surface rule: an active navigation that is still loading
        // shows only the loading card; the iframe document loads hidden until its
        // own generation's load event readies it (never a 50/50 split).
        if (window.state && window.state.activeInst === id) {
            const loadingLive = (window.state.instances || []).find((entry) => entry && entry.id === id);
            if (loadingLive && this._presentationFor(loadingLive) && this._navStateFor(id) !== 'ready') {
                frame.hidden = true;
                const framesHost = panel && panel.querySelector('#dsh-frames');
                if (framesHost) framesHost.hidden = true;
                if (panel) {
                    const sessNow = this._navSessions.get(id);
                    const isLong = !!(sessNow && sessNow.longLoading);
                    this._showLoading(panel, {
                        title: 'Loading interface…',
                        lines: isLong ? ['instance:  ' + id, 'The interface is taking a long time to load.'] : ['instance:  ' + id, 'The interface is still loading.'],
                        showReload: isLong, reloadId: id, icon: 'spinner',
                    });
                }
            }
        }
    }
    // Manual Reload / Retry: re-acquire the CURRENT tracked iframe and
    // start a fresh generation. Never writes backend process state.
    reloadFrame(id) {
        const frame = this._frames && this._frames.get(id);
        if (!frame || !frame.isConnected) return;
        const panel = document.getElementById('dsh-panel');
        this._beginNavigation(id, frame, panel, () => {
            // Issue #167 T26 D-RELOAD finding: remote embeds load from a dedicated
            // proxy origin (cross-origin to the main page), so touching
            // contentWindow.location.reload throws SecurityError synchronously.
            // Prefer location.reload() when same-origin, and fall back to
            // reassigning the iframe's own src attribute (allowed cross-origin)
            // when Location access is denied or absent.
            let didReload = false;
            try {
                if (frame.contentWindow && frame.contentWindow.location && typeof frame.contentWindow.location.reload === 'function') {
                    frame.contentWindow.location.reload();
                    didReload = true;
                }
            } catch (_err) {
                didReload = false;
            }
            if (!didReload) {
                const target = (frame.dataset && frame.dataset.src) || (frame.getAttribute && frame.getAttribute('src')) || frame.src || '';
                if (target) frame.src = target;
            }
        });
    }
    _showPresentationLoading(panel, inst) {
        const pres = this._presentationFor(inst);
        if (!pres || !panel) return false;
        const frame = (this._frames && inst && this._frames.get(inst.id)) || null;
        const framesHost = panel.querySelector('#dsh-frames');
        const hasLiveSrc = !!(frame && frame.isConnected && frame.dataset && frame.dataset.src);
        const detailLines = [pres.description, ...(pres.lines || [])].filter(Boolean);
        const lastErrorLine = pres.lastError ? 'last_error:  ' + pres.lastError : '';
        if (frame && frame.style) {
            if (pres.status !== 'stopping') frame.style.pointerEvents = '';
            if (pres.status !== 'stopping') frame.style.opacity = '';
        }
        if (pres.status === 'running') {
            if (hasLiveSrc) {
                const navState = this._navStateFor(inst.id);
                if (navState === 'ready') {
                    if (framesHost) framesHost.hidden = false;
                    frame.hidden = false;
                    this._hideLoading(panel);
                    return true;
                }
                if (framesHost) framesHost.hidden = true;
                frame.hidden = true;
                if (navState === 'error') {
                    this._showLoading(panel, {
                        title: 'Interface failed to load',
                        lines: ['instance:  ' + inst.id, 'The embedded interface reported a load error.'],
                        showReload: true, reloadId: inst.id, icon: 'none',
                    });
                } else {
                    const sessLoading = this._navSessions.get(inst.id);
                    const isLong = !!(sessLoading && sessLoading.longLoading);
                    this._showLoading(panel, {
                        title: 'Loading interface…',
                        lines: isLong ? ['instance:  ' + inst.id, 'The interface is taking a long time to load.'] : ['instance:  ' + inst.id, 'The interface is still loading.'],
                        showReload: isLong, reloadId: inst.id, icon: 'spinner',
                    });
                }
                return true;
            }
            // Process running, address not delivered yet: single status card.
            if (framesHost) framesHost.hidden = true;
            if (frame) frame.hidden = true;
            this._showLoading(panel, { title: pres.panelTitle, lines: detailLines, icon: 'spinner' });
            return true;
        }
        if (pres.status === 'unhealthy') {
            if (hasLiveSrc) {
                // Owner-approved v3 banner (status-banner-layout.png): left 22px
                // icon + right left-aligned title/desc and last_error; iframe kept below.
                if (framesHost) framesHost.hidden = false;
                frame.hidden = false;
                this._showLoading(panel, {
                    title: pres.panelTitle, lines: lastErrorLine ? [lastErrorLine] : [],
                    compact: true, icon: 'unhealthy', bannerTone: 'unhealthy',
                    bannerDesc: 'The process is still running and can be stopped.',
                });
            } else {
                if (framesHost) framesHost.hidden = true;
                this._showLoading(panel, { title: pres.panelTitle, lines: detailLines, icon: 'unhealthy' });
            }
            return true;
        }
        if (pres.status === 'stopping') {
            if (hasLiveSrc) {
                if (framesHost) framesHost.hidden = false;
                frame.hidden = false;
                frame.style.pointerEvents = 'none';
                frame.style.opacity = '0.55';
                this._showLoading(panel, {
                    title: pres.panelTitle, lines: lastErrorLine ? [lastErrorLine] : [],
                    compact: true, icon: 'stopping', bannerTone: 'stopping',
                    bannerDesc: 'The old interface is visible but not interactive.',
                });
            } else {
                if (framesHost) framesHost.hidden = true;
                if (frame) frame.hidden = true;
                this._showLoading(panel, { title: pres.panelTitle, lines: detailLines, icon: 'stopping' });
            }
            return true;
        }
        // starting / stopped / failed / exited / unknown: single full status card,
        // no iframe shown, one shared ring-family icon slot. Only starting spins.
        if (framesHost) framesHost.hidden = true;
        if (frame) frame.hidden = true;
        const stateIcon = pres.status === 'starting' ? 'spinner'
            : ((pres.status === 'stopped' || pres.status === 'failed' || pres.status === 'exited') ? pres.status : 'none');
        this._showLoading(panel, { title: pres.panelTitle, lines: detailLines, icon: stateIcon });
        return true;
    }

    activate(session, container) {
        const termContainer = document.getElementById('terminal-container');
        const dshPanel = document.getElementById('dsh-panel');
        const dshWarning = document.getElementById('dsh-scope-warning');

        if (termContainer) termContainer.style.display = 'none';
        if (dshPanel) dshPanel.hidden = false;

        this._pruneStaleFrames();
        this._updateRemoteMask(dshPanel);

        const inst = session.instance;
        // Re-baseline the sync gate on every activation (issue #120): the
        // prev this activation leaves behind must describe THIS instance in
        // its CURRENT status, so a stale prev from a previous activation can
        // never make the next syncStatus() tick re-fire the teardown.
        this._syncPrevStatus.set(session.id, inst ? inst.status : undefined);
        if (inst && inst.status !== 'failed' && this._missingRecoveryChecked) this._missingRecoveryChecked.delete(session.id);
        if (inst && this._isTerminalStatus(inst.status) && this._presentationFor(inst)) {
            this.teardownStopped(session);
            return;
        }
        if (inst && inst.status === 'stopped') {
            this.teardownStopped(session);
            return;
        }

        const frame = this._frameFor(session.id, dshPanel);
        this._showOnly(frame);

        if (frame.dataset.instance === session.id && frame.dataset.src && this._navStateFor(session.id) === 'ready') {
            frame.hidden = false;
            this._hideLoading(dshPanel);
        } else if (frame.dataset.instance === session.id && frame.dataset.src && this._navStateFor(session.id) === 'loading') {
            frame.hidden = false;
            this._showLoading(dshPanel, {
                title: 'Loading interface…',
                lines: ['instance:  ' + session.id],
                showReload: false, reloadId: session.id,
            });
        } else {
            frame.hidden = true;
            if (!this._showPresentationLoading(dshPanel, inst)) {
                this._showLoading(dshPanel, {
                    lines: ['instance:  ' + session.id],
                });
            }
        }

        if (dshWarning) {
            dshWarning.hidden = true;
            dshWarning.textContent = '';
        }

        this._stopMonitoring();
        this._currentFrame = frame;
        this._startPolling(session, dshPanel, frame);
        this._startScopeMonitoring(session, dshPanel, dshWarning);
        if (inst && this._presentationFor(inst)) this._showPresentationLoading(dshPanel, inst);
    }

    // teardownStopped — the single truth for what "this instance is
    // stopped" means for this renderer (issue #120). Called from
    // activate()'s stopped branch AND from syncStatus() when a refresh
    // tick observes the instance ENTER the terminal bucket: a stop
    // performed in another browser never changes this page's selection,
    // so activate() never re-runs and the embedded page would otherwise
    // stay alive and interactive forever.
    teardownStopped(session) {
        const dshPanel = document.getElementById('dsh-panel');
        const dshWarning = document.getElementById('dsh-scope-warning');
        this.destroyFrame(session.id);
        // Hide EVERY cached frame, not just the stopped one: switching
        // from a running dsh-web instance to this stopped one never ran
        // deactivate() (selectInstance only deactivates a DIFFERENT
        // renderer), so the previous instance's keep-alive iframe is
        // still visible and would stack half/half under the stopped
        // overlay (issue #96). Only the overlay should be on screen.
        this._showOnly(null);
        if (dshWarning) {
            dshWarning.hidden = true;
            dshWarning.textContent = '';
        }
        // Abort BOTH polling loops: the ready-wait poll (which would
        // otherwise keep re-navigating a dead backend) and the scope poll (the scope endpoint answers 200
        // forever for a stopped instance, so it never ends on its own).
        if (this._abort) this._abort.aborted = true;
        this._stopMonitoring();
        this._currentFrame = null;
        // Deliberate convergence (issue #120 review ruling): the whole
        // terminal bucket — stopped, failed and exited — lands on THIS
        // stopped placeholder, so activate() keeps its exact `'stopped'`
        // match ON PURPOSE: a directly-selected failed instance must keep
        // the poll-owned missing-dsh dialog flow (activate()
        // re-baselines the sync gate with the current status, so syncStatus
        // never re-fires for it — no flicker). The failed / exited entries
        // that reach here through syncStatus carry their reason instead:
        // ONE extra line in the timeout overlay's format, while a plain
        // `stopped` activation keeps today's exact placeholder.
        const pres = this._presentationFor(session.instance);
        if (pres) {
            this._showPresentationLoading(dshPanel, session.instance);
            if (pres.status === 'failed') this._checkMissingDsh(session.instance);
            return;
        }
        const lines = ['instance:  ' + session.id];
        if (session.instance && session.instance.status && session.instance.status !== 'stopped') {
            lines.push('status:    ' + session.instance.status + (session.instance.last_error ? ' — ' + session.instance.last_error : ''));
        }
        this._showLoading(dshPanel, {
            title: 'dsh instance stopped',
            lines: lines,
        });
    }

    _checkMissingDsh(inst) {
        if (!inst || !inst.id || !this._missingRecoveryChecked || this._missingRecoveryChecked.has(inst.id)) return;
        this._missingRecoveryChecked.add(inst.id);
        fetch('/api/instances/dsh?id=' + encodeURIComponent(inst.id))
            .then((resp) => (resp.ok ? resp.json() : null))
            .then((data) => {
                if (!data || !data.missing_dsh) return;
                const live = window.state && window.state.instances
                    ? window.state.instances.find(i => i.id === inst.id)
                    : null;
                if (live && live.status === 'failed' && window.state.activeInst === inst.id) {
                    this._showMissingDialog(inst.id, data.missing_dsh);
                }
            })
            .catch(() => {});
    }

    // Poll-driven status self-heal (issue #120). refresh() calls this
    // for the ACTIVE instance on every ~2s tick. Tears the panel down
    // exactly once, on ENTRY into the terminal bucket (same
    // enteringTerminalBucket gate as syncActiveTerminalStatus): pending
    // (starting/stopping) and live statuses never trigger (issue #80),
    // and an already-stopped instance is never torn down or repainted
    // again on later ticks.
    // Caller contract: syncActiveWebStatus dispatches the ACTIVE instance
    // only, and an instance becomes active solely through selectInstance()
    // -> activate(), so activate() always re-baselines the gate before the
    // first syncStatus tick; the `prev === undefined || prev === null` arm
    // below is defensive.
    syncStatus(inst) {
        if (!inst || !inst.id) return;
        const classifyTerminal = (s) => typeof window.isInstanceTerminalStatus === 'function'
            ? window.isInstanceTerminalStatus(s)
            : !(s === 'running' || s === 'unhealthy'
                || s === 'starting' || s === 'stopping');
        const isTerminal = classifyTerminal(inst.status);
        const prev = this._syncPrevStatus.get(inst.id);
        this._syncPrevStatus.set(inst.id, inst.status);
        if (!isTerminal) {
            if (this._presentationFor(inst)) this._showPresentationLoading(document.getElementById('dsh-panel'), inst);
            return;
        }
        const prevTerminal = classifyTerminal(prev);
        const enteringTerminalBucket = prev === undefined || prev === null || !prevTerminal;
        if (!enteringTerminalBucket) {
            if (this._presentationFor(inst)) this._showPresentationLoading(document.getElementById('dsh-panel'), inst);
            return;
        }
        // The instance object travels with the session so teardownStopped can
        // put the failure reason on the placeholder (activate() passes its own
        // session, this path only has the polled instance).
        this.teardownStopped({ id: inst.id, instance: inst });
        // One-shot missing-dsh recovery check (issue #120 review): the
        // teardown above aborts the ready-wait poll — the dialog's only
        // other driver — so a dsh instance that ENTERS failed (missing_dsh
        // is failed-only per the backend) must re-check the SAME info
        // endpoint here instead, or the recovery dialog could be lost to
        // the teardown-vs-tick race. The entering gate makes this exactly
        // ONE request per terminal transition (same shape as the PTY
        // precedent, where entering the terminal bucket fires loadLog
        // once), which also makes the dialog-opening deterministic; a
        // restart migrates onto a fresh instance id whose own terminal
        // entry runs this same check. Fire-and-forget (syncStatus must
        // stay synchronous): any fetch/parse error is swallowed — the
        // stopped placeholder stands on its own. With the shared
        // presentation, teardownStopped already ran the guarded check.
        if (inst.status === 'failed' && !this._presentationFor(inst)) {
            fetch('/api/instances/dsh?id=' + encodeURIComponent(inst.id))
                .then((resp) => (resp.ok ? resp.json() : null))
                .then((data) => {
                    if (!data || !data.missing_dsh) return;
                    // Stale-response guard (issue #120 review): the fetch is
                    // fire-and-forget, so it can resolve long AFTER the user
                    // switched to another tab, the instance was deleted, or a
                    // restart moved its status on. _dialogShownFor /
                    // _dismissedMissingFor keep duplicates quiet but not a
                    // dialog for an id the user is no longer looking at, so
                    // re-check the live state at response time: still listed,
                    // still failed, still active. Otherwise skip silently —
                    // switching back re-runs activate()'s poll, which re-drives
                    // the dialog from this same endpoint, so nothing is lost.
                    const live = window.state && window.state.instances
                        ? window.state.instances.find(i => i.id === inst.id)
                        : null;
                    if (live && live.status === 'failed' && window.state.activeInst === inst.id) {
                        // Reuses the poll's dialog verbatim: its guards
                        // (_dialogShownFor / _dismissedMissingFor) keep
                        // the already-open and cancelled cases quiet.
                        this._showMissingDialog(inst.id, data.missing_dsh);
                    }
                })
                .catch(() => {});
        }
    }

    deactivate() {
        if (this._abort) this._abort.aborted = true;
        this._stopMonitoring();
        if (this._currentFrame) this._currentFrame.hidden = true;
        this._currentFrame = null;
        const dshPanel = document.getElementById('dsh-panel');
        if (dshPanel) dshPanel.hidden = true;
    }

    cleanup() {
        if (this._abort) this._abort.aborted = true;
        this._stopMonitoring();
        if (this._frames) {
            for (const frame of this._frames.values()) {
                this._removeFrameNavHandlers(frame);
                if (frame.isConnected) frame.remove();
            }
            this._frames.clear();
        }
        if (this._frameLoadingTimers) {
            for (const timerID of this._frameLoadingTimers.values()) clearTimeout(timerID);
            this._frameLoadingTimers.clear();
        }
        if (this._navSessions) this._navSessions.clear();
        this._currentFrame = null;
    }

    destroyFrame(id) {
        if (!this._frames) return;
        const frame = this._frames.get(id);
        if (frame) {
            this._removeFrameNavHandlers(frame);
            if (frame.isConnected) frame.remove();
            this._frames.delete(id);
        }
        this._clearFrameLoadingTimer(id);
        if (this._navSessions) this._navSessions.delete(id);
        if (this._currentFrame === frame) this._currentFrame = null;
    }

    // ---- loading overlay (same pattern as opencode-web's) ----

    _ensureLoading(dshPanel) {
        if (!dshPanel) return null;
        let el = dshPanel.querySelector('#dsh-loading');
        if (!el) {
            el = document.createElement('div');
            el.id = 'dsh-loading';
            el.innerHTML =
                '<div class="dsh-loading-spinner"></div>\n' +
                '<div class="dsh-loading-title">Starting dsh server…</div>\n' +
                '<div class="dsh-loading-info"></div>';
            const frames = dshPanel.querySelector('#dsh-frames');
            if (frames) dshPanel.insertBefore(el, frames);
            else dshPanel.appendChild(el);
            const reloadBtn = document.createElement('button');
            reloadBtn.type = 'button';
            reloadBtn.className = 'web-loading-reload';
            reloadBtn.textContent = 'Reload';
            reloadBtn.hidden = true;
            el.appendChild(reloadBtn);
        }
        let iconSlot = el.querySelector('.web-status-icon');
        if (!iconSlot) {
            iconSlot = document.createElement('div');
            iconSlot.className = 'web-status-icon';
            iconSlot.id = 'dsh-status-icon';
            iconSlot.setAttribute('aria-hidden', 'true');
            iconSlot.hidden = true;
            const titleEl = el.querySelector('.dsh-loading-title');
            if (titleEl) el.insertBefore(iconSlot, titleEl);
            else el.appendChild(iconSlot);
        }
        let bannerDesc = el.querySelector('.web-banner-desc');
        if (!bannerDesc) {
            bannerDesc = document.createElement('div');
            bannerDesc.className = 'web-banner-desc';
            bannerDesc.hidden = true;
            bannerDesc.textContent = '';
            const infoEl = el.querySelector('.dsh-loading-info');
            if (infoEl) el.insertBefore(bannerDesc, infoEl);
            else el.appendChild(bannerDesc);
        }
        return el;
    }

    _showLoading(dshPanel, info) {
        const el = this._ensureLoading(dshPanel);
        if (!el) return;
        if (info) {
            if (typeof info.title === 'string') el.querySelector('.dsh-loading-title').textContent = info.title;
            const infoEl = el.querySelector('.dsh-loading-info');
            if (infoEl && Array.isArray(info.lines)) infoEl.textContent = info.lines.join('\n');
            const reloadBtn = el.querySelector('.web-loading-reload');
            if (reloadBtn) {
                reloadBtn.hidden = !info.showReload;
                if (info.showReload && info.reloadId) {
                    const renderer = this;
                    const panel = dshPanel;
                    reloadBtn.onclick = () => renderer.reloadFrame(info.reloadId, panel);
                }
            }
        }
        // Shared presentation passes an explicit `icon` key ('spinner' or a static
        // ring-family key or 'none') and uses ONLY the unified .web-status-icon slot;
        // legacy hosts without an `icon` key keep their original spinner element.
        const isSharedIcon = !!(info && Object.prototype.hasOwnProperty.call(info, 'icon'));
        const iconKey = isSharedIcon && DSH_STATUS_ICON_SVG[info.icon] ? info.icon : '';
        const iconEl = el.querySelector('.web-status-icon');
        if (iconEl) {
            if (iconKey) {
                iconEl.dataset.icon = iconKey;
                if (iconEl.dataset.iconKey !== iconKey) {
                    iconEl.dataset.iconKey = iconKey;
                    iconEl.innerHTML = DSH_STATUS_ICON_SVG[iconKey];
                }
                iconEl.hidden = false;
            } else if (!iconEl.hidden || iconEl.dataset.icon) {
                iconEl.hidden = true;
                delete iconEl.dataset.icon;
                delete iconEl.dataset.iconKey;
                iconEl.innerHTML = '';
            }
        }
        el.dataset.compact = (info && info.compact) ? 'true' : 'false';
        const isCompactShared = !!(info && info.compact === true && isSharedIcon);
        const bannerDesc = el.querySelector('.web-banner-desc');
        const infoBlock = el.querySelector('.dsh-loading-info');
        if (bannerDesc) {
            const descText = isCompactShared && info && typeof info.bannerDesc === 'string' ? info.bannerDesc : '';
            bannerDesc.textContent = descText;
            bannerDesc.hidden = !descText;
        }
        if (infoBlock) infoBlock.hidden = isCompactShared ? !String(infoBlock.textContent || '').trim() : false;
        el.dataset.bannerTone = isCompactShared && info && info.bannerTone ? String(info.bannerTone) : '';
        const spinnerEl = el.querySelector('.dsh-loading-spinner');
        if (spinnerEl) spinnerEl.hidden = isSharedIcon ? true : !!(info && info.spinner === false);
        el.hidden = false;
    }

    _hideLoading(dshPanel) {
        const el = dshPanel && dshPanel.querySelector('#dsh-loading');
        if (el) {
            el.hidden = true;
            const bd = el.querySelector('.web-banner-desc');
            if (bd) { bd.textContent = ''; bd.hidden = true; }
        }
    }

    _frameFor(id, dshPanel) {
        if (!this._frames) this._frames = new Map();
        let frame = this._frames.get(id);
        if (!frame || !frame.isConnected) {
            frame = document.createElement('iframe');
            frame.className = 'dsh-frame';
            frame.setAttribute('sandbox', 'allow-scripts allow-same-origin allow-forms allow-popups');
            frame.dataset.instance = '';
            frame.dataset.src = '';
            frame.hidden = true;
            const host = dshPanel && dshPanel.querySelector('#dsh-frames');
            (host || dshPanel).appendChild(frame);
            this._frames.set(id, frame);
        }
        return frame;
    }

    _showOnly(active) {
        if (!this._frames) return;
        for (const [id, frame] of this._frames) {
            if (!frame.isConnected) {
                this._frames.delete(id);
                continue;
            }
            if (frame !== active) frame.hidden = true;
        }
    }

    _pruneStaleFrames() {
        if (!this._frames) return;
        const instances = (window.state && window.state.instances) || [];
        const live = new Set(instances.filter(i => i.kind === 'dsh-web').map(i => i.id));
        const activeId = window.state && window.state.activeInst;
        for (const [id, frame] of this._frames) {
            const keep = frame.isConnected && (live.has(id) || id === activeId);
            if (!keep) {
                this._removeFrameNavHandlers(frame);
                if (frame.isConnected) frame.remove();
                this._frames.delete(id);
                this._clearFrameLoadingTimer(id);
                if (this._navSessions) this._navSessions.delete(id);
                if (this._currentFrame === frame) this._currentFrame = null;
            }
        }
    }

    // ---- ready polling + info ----

    _startPolling(session, dshPanel, frame) {
        if (this._abort) this._abort.aborted = true;
        const abort = { aborted: false };
        this._abort = abort;

        const id = session.id;
        const POLL_MS = 500;

        const tick = async () => {
            if (abort.aborted) return;
            // Issue #143 T24: the credential is proven dead. This loop uses a
            // bare fetch AND its success branch navigates the iframe (the
            // renderer's "auto-recovery dial" — a fresh cross-origin first
            // navigation), so once the latch is set it must do neither: no
            // request charged against the per-IP auth limiter, no new iframe
            // navigation. Same stop signal #137 put on the scope poll below.
            // The only recovery is the full page load after a re-login, whose
            // fresh activate() builds a fresh iframe and a fresh poll.
            if (window.state && window.state.authExpired === true) return;
            // Issue #167 T24 (§4.5): the backend ready timeout is the only
            // startup-failure verdict. While the backend still reports
            // starting, keep waiting and let the shared presentation
            // (created_at) render the status lines — never fabricate a
            // frontend "Startup timed out" failure here.
            try {
                const resp = await fetch('/api/instances/dsh?id=' + encodeURIComponent(id));
                if (abort.aborted) return;
                // T24 rework F1: the revoke can land WHILE this request is in
                // flight. What comes back is a dial instruction (frame.src =
                // the tokenized iframe src, a NEW cross-origin first
                // navigation), so the latch is re-asked after the await and
                // before any navigation: the late answer is dropped.
                if (window.state && window.state.authExpired === true) return;
                if (resp.ok) {
                    const data = await resp.json();
                    if (data.iframe_src) {
                        // The instance recovered (restart / install):
                        // drop any dismissed-missing state and close the
                        // dialog if it is still open.
                        this._dismissedMissingFor = null;
                        this._closeMissingDialog();
                        if (frame) {
                            const src = this._tokenizeIframeSrc(data.iframe_src);
                            this._versionUnsupported = !!(data.version && !data.version_supported);
                            // Remote-capability is also only meaningful
                            // once the blob carried a version (pre-ready
                            // polls return the zero value). Re-read from
                            // the persisted blob every tick — that is
                            // what picks the flag up on the first poll
                            // after readiness — but the blob is a snapshot
                            // fixed at ready/proxy time (see the note on
                            // _remoteIncapableMessage), so an in-place dsh
                            // upgrade does NOT flip this mid-session; a
                            // re-spawn picks up the new binary.
                            this._remoteIncapable = !!(data.version && data.remote_capable === false);
                            this._remoteMinVersion = data.min_remote_version || '0.2.0';
                            this._dshVersion = data.version || '';
                            // overlay_verified is only meaningful once the
                            // blob carried a version (pre-ready polls return
                            // the zero value).
                            this._overlayIneffective = !!(data.version && data.overlay_verified === false);
                            this._refreshWarning(document.getElementById('dsh-scope-warning'));
                            this._updateRemoteMask(dshPanel);
                            if (frame.dataset.instance !== id || frame.dataset.src !== src) {
                                // New navigation generation: reset to
                                // loading before assigning the new src;
                                // the frame readies only on its load.
                                this._beginNavigation(id, frame, dshPanel, () => {
                                    frame.dataset.instance = id;
                                    frame.dataset.src = src;
                                    frame.src = src;
                                    frame.hidden = false;
                                });
                            } else {
                                if (this._navStateFor(id) === 'ready') {
                                    frame.hidden = false;
                                    this._hideLoading(dshPanel);
                                } else if (!this._presentationFor(((window.state && window.state.instances || []).find((entry) => entry && entry.id === id) || null))) {
                                    frame.hidden = false;
                                }
                            }
                        }
                        if (typeof window.renderInstanceStatusPanel === 'function') window.renderInstanceStatusPanel();
                        return;
                    }
                    // Failed instance with a missing-dsh state → the three-way dialog (npx / install / cancel),
                    // driven by this poll. A cancel only suppresses the dialog (never stops the poll); a restart mints
                    // a fresh instance id, so the dismissal keyed to the old id does not carry over and the dialog
                    // re-appears for a new instance that still fails. If the issue #120 sync path tears a failed
                    // instance down instead, this poll is aborted and syncStatus's own one-shot missing-dsh re-check
                    // surfaces the dialog; the guided npx/install flows close it themselves after the restart.
                    if (data.missing_dsh) {
                        this._showMissingDialog(id, data.missing_dsh);
                    }
                }
            } catch (e) {
                // network blip; continue polling
            }
            // Elapsed/status lines come only from the shared presentation
            // (created_at), never from an activation-local startedAt.
            if (window.state && window.state.activeInst === id && this._currentFrame === frame) {
                const live = (window.state.instances || []).find((entry) => entry && entry.id === id);
                if (live && this._presentationFor(live)) this._showPresentationLoading(dshPanel, live);
            }
            setTimeout(tick, POLL_MS);
        };
        tick();
    }

    // _tokenizeIframeSrc: verify that a remote iframe src carries a server-minted
    // credential, never minting or editing anything in page JS. Since T45 the
    // server (handleInstanceDshInfo) appends a one-shot dsh lease parameter
    // (mw_lease=, authq.LeaseQueryParam) instead of a master credential; the proxy
    // verifies it on the first navigation, plants its HttpOnly cookie on the embed
    // origin and redirects to a clean URL. Legacy server-tokenized links with a
    // token= query parameter are also accepted. Locally no query credential is needed.
    _tokenizeIframeSrc(src) {
        if (window.isRemoteAccess()) {
            const hasCredential = typeof src === 'string' && /[?&](?:mw_lease|token)=/.test(src);
            this._remoteAuthMissing = !hasCredential;
            return src;
        }
        this._remoteAuthMissing = false;
        return src;
    }

    // ---- remote-access mask ----

    // NOTE: unreachable at runtime while minRemoteVersion == minVersion
    // (both 0.2.0, and isRemoteCapable / hardVersionOK apply the same
    // core-only comparison), so Blob.RemoteCapable can never be false
    // for anything this code spawns. The remote-incapable paths that
    // render this message are KEPT as cheap insurance, at zero runtime
    // cost today: the two floors are deliberately SEPARATE constants —
    // minVersion gates spawn, minRemoteVersion gates the remote bridge
    // — so a future dsh could once again lack the bridge capability
    // while still being spawnable, which is exactly when this branch
    // becomes live again. (The earlier justifications — a blob
    // persisted by an older myworktree, or an in-place dsh downgrade —
    // were traced and are NOT reachable: ReconcileRunningOnStartup
    // marks a pre-upgrade instance stopped at startup and activate()
    // returns early for stopped instances without ever polling it, and
    // the blob is written once at ready/proxy time and never
    // re-derived, so a later downgrade cannot rewrite it.) Removing UI
    // paths late is riskier than keeping them.
    _remoteIncapableMessage() {
        const min = this._remoteMinVersion || '0.2.0';
        const version = this._dshVersion || 'an older dsh';
        return 'Managed dsh-web instances require dsh ≥ ' + min + ': 0.1.x is no longer ' +
            'supported (0.2 replaced the dotted RPC method names with <namespace>/<method> ' +
            'endpoints and nests every verb argument at payload.args.request); this instance ' +
            'runs dsh ' + version + '. Restart it with an upgraded dsh.';
    }

    // Issue #72: dsh without the remote bridge cannot sync the SPA's
    // session/workspace lists (its WebSocket connection fails on remote
    // networks), so for those instances the whole frame area is covered
    // with a gray mask that also blocks interaction. Remote-capable
    // instances carry the bridge and render unmasked remotely; local
    // pages never see the mask.
    _updateRemoteMask(dshPanel) {
        const frames = dshPanel && dshPanel.querySelector('#dsh-frames');
        if (!frames) return;
        let mask = frames.querySelector('#dsh-remote-mask');
        if (window.isRemoteAccess() && this._remoteIncapable) {
            if (!mask) {
                mask = document.createElement('div');
                mask.id = 'dsh-remote-mask';
                const card = document.createElement('div');
                card.className = 'dsh-remote-mask-card';
                card.textContent = '⚠ ' + this._remoteIncapableMessage();
                mask.appendChild(card);
                frames.appendChild(mask);
            }
            mask.hidden = false;
        } else if (mask) {
            mask.hidden = true;
        }
    }

    // ---- scope monitoring + warning bar ----

    _startScopeMonitoring(session, dshPanel, dshWarning) {
        const abort = { aborted: false };
        this._scopeAbort = abort;
        const id = session.id;
        const tick = async () => {
            if (abort.aborted) return;
            // Issue #137: the main page reported the credential dead, and this
            // poll uses a bare fetch (not window.api), so it has to honour the
            // same stop signal itself — every request here would 401 and be
            // charged against the auth limiter. Re-activation after re-login
            // starts a fresh poll.
            if (window.state && window.state.authExpired === true) {
                this._stopMonitoring();
                return;
            }
            // Self-stop (issue #120): the backend answers 200 for a
            // stopped instance forever, so the poll must watch the
            // instance status itself. Gone or terminal → clear the
            // warning bar (no residue over the stopped placeholder), run
            // the symmetric cleanup (_stopMonitoring: nulls the abort
            // handle and resets the warning-state flags, so this branch
            // lands in the same final state as the teardownStopped path —
            // idempotent when that path already ran) and do NOT
            // reschedule.
            const inst = window.state && window.state.instances
                ? window.state.instances.find(i => i.id === id)
                : null;
            const terminalNow = !inst || (typeof window.isInstanceTerminalStatus === 'function'
                ? window.isInstanceTerminalStatus(inst.status)
                : !(inst.status === 'running' || inst.status === 'unhealthy'
                    || inst.status === 'starting' || inst.status === 'stopping'));
            if (terminalNow) {
                if (dshWarning) {
                    dshWarning.hidden = true;
                    dshWarning.textContent = '';
                }
                this._stopMonitoring();
                return;
            }
            try {
                const resp = await fetch('/api/instances/dsh/scope?id=' + encodeURIComponent(id));
                if (abort.aborted) return;
                if (resp.ok) {
                    const data = await resp.json();
                    this._scope = data.scope || 'in-scope';
                    this._scopeDir = data.directory || '';
                    this._foreignSessions = data.foreign_active_sessions || [];
                    this._refreshWarning(dshWarning);
                }
            } catch (e) {
                // network blip; keep last state
            }
            setTimeout(tick, 1500);
        };
        tick();
    }

    _stopMonitoring() {
        if (this._scopeAbort) this._scopeAbort.aborted = true;
        this._scopeAbort = null;
        this._versionUnsupported = false;
        this._overlayIneffective = false;
        this._remoteIncapable = false;
        this._scope = 'in-scope';
        this._scopeDir = '';
        this._remoteAuthMissing = false;
        this._foreignSessions = [];
    }

    _refreshWarning(dshWarning) {
        if (!dshWarning) return;
        // 0. Remote access (issue #72) — dsh without the remote bridge
        //    cannot sync the SPA's session/workspace lists over remote
        //    networks (WebSocket upgrade dies), so the embed is unusable
        //    for those instances; the frame area is masked (see
        //    _updateRemoteMask). Remote-capable instances carry the
        //    bridge and are fine. Highest priority: every other warning
        //    is moot while this one applies.
        // Branch 0 — currently unreachable while minRemoteVersion ==
        // minVersion (see _remoteIncapableMessage's note): nothing this
        // code spawns passes the hard gate but fails the remote floor.
        // Retained as cheap insurance — the two floors are deliberately
        // separate constants, so a future dsh could be spawnable yet
        // lack the remote bridge, and this branch becomes live then.
        if (window.isRemoteAccess() && this._remoteIncapable) {
            dshWarning.hidden = false;
            dshWarning.classList.add('dsh-warning-danger');
            dshWarning.textContent = '⚠ ' + this._remoteIncapableMessage();
            return;
        }
        // 1. Remote auth missing — the iframe cannot load at all
        //    (highest priority; the page will never render).
        if (this._remoteAuthMissing) {
            dshWarning.hidden = false;
            dshWarning.classList.add('dsh-warning-danger');
            dshWarning.textContent = '⚠ Remote access requires authentication: the server issued this embed no credential, so the dsh panel cannot load. Log in on the main page and reload this page';
            return;
        }
        // 2. Restriction effectiveness (version / overlay).
        if (this._versionUnsupported || this._overlayIneffective) {
            dshWarning.hidden = false;
            dshWarning.classList.add('dsh-warning-danger');
            dshWarning.textContent = '⚠ dsh version is too new or the restrict overlay is not effective — cross-worktree entries may not be disabled. Upgrade myworktree or use a supported version (0.2.x)';
            return;
        }
        // 3. Foreign-process active sessions (dsh upstream single-writer
        //    boundary): opening them in the embed can corrupt the log.
        if (this._foreignSessions && this._foreignSessions.length > 0) {
            dshWarning.hidden = false;
            dshWarning.classList.remove('dsh-warning-danger');
            dshWarning.textContent = '⚠ Detected ' + this._foreignSessions.length +
                ' dsh session(s) being actively written by other processes; opening them in the embedded UI may corrupt their logs (dsh upstream limitation). Wait until the sessions are idle before opening them';
            return;
        }
        // 4. Out of scope (the proxy observed a workspace/session RPC
        // targeting a directory != worktree).
        if (this._scope === 'out-of-scope') {
            dshWarning.hidden = false;
            dshWarning.classList.remove('dsh-warning-danger');
            dshWarning.textContent = '⚠ dsh has left the worktree scope' + (this._scopeDir ? ': ' + this._scopeDir : '');
            return;
        }
        // 5. Normal.
        dshWarning.hidden = true;
        dshWarning.textContent = '';
    }

    // ---- missing-dependency dialog ----

    _showMissingDialog(id, missing) {
        if (this._dialogShownFor === id) return; // already open for this instance
        if (this._dismissedMissingFor === id) return; // user cancelled; stay quiet until a restart
        this._dialogShownFor = id;
        this._installConfirmFor = null;
        const dlg = document.getElementById('modal-dsh-missing');
        if (!dlg) return;
        document.getElementById('dsh-missing-title').textContent = 'dsh is not installed';
        document.getElementById('dsh-missing-body').textContent =
            'No dsh executable found in PATH. Choose how to start this instance (suggested pin: ' +
            (missing.suggested_pin || '') + '):';
        const btnInstall = document.getElementById('dsh-missing-install');
        if (btnInstall) {
            btnInstall.style.display = missing.npm_available ? '' : 'none';
            btnInstall.textContent = 'Install now (npm install -g)';
        }
        document.getElementById('dsh-missing-progress').hidden = true;
        document.getElementById('dsh-missing-error').hidden = true;
        dlg.showModal();
    }

    _closeMissingDialog() {
        this._dialogShownFor = null;
        const dlg = document.getElementById('modal-dsh-missing');
        if (dlg && dlg.open) dlg.close();
    }

    async _chooseMissingAction(id, action) {
        // Entry guard covers npx/install busy and any in-flight restart leg
        // before any await or two-step confirm branch.
        if (this._missingActionInFlight) return;
        const dlg = document.getElementById('modal-dsh-missing');
        const progress = document.getElementById('dsh-missing-progress');
        const errorEl = document.getElementById('dsh-missing-error');
        const setBusy = (busy, text, busyButtonId) => {
            this._missingActionInFlight = busy;
            const buttons = dlg ? dlg.querySelectorAll('button') : [];
            for (const b of buttons) {
                b.disabled = busy;
                b.setAttribute('aria-busy', String(!!(busy && busyButtonId && b.id === busyButtonId)));
            }
            if (progress) {
                progress.hidden = !busy;
                if (text) progress.textContent = text;
            }
            // Only entering busy hides errorEl; setBusy(false) never hides it
            // so failure text written after unlock stays visible.
            if (busy && errorEl) errorEl.hidden = true;
            if (!busy) {
                const btnInstall = document.getElementById('dsh-missing-install');
                if (btnInstall) btnInstall.textContent = 'Install now (npm install -g)';
            }
        };
        if (action === 'install' && this._installConfirmFor !== id) {
            // Two-step confirm: the install rewrites the global npm
            // prefix (may touch every user's environment when the
            // daemon runs as root) — make the user click twice. First click
            // only swaps copy and never enters busy.
            this._installConfirmFor = id;
            const btn = document.getElementById('dsh-missing-install');
            if (btn) btn.textContent = 'Confirm install? This runs npm install -g and modifies the global npm prefix (needs write permission, ~30s)';
            return;
        }
        if (action !== 'npx' && action !== 'install') {
            // Cancel: keep the instance failed (per the dialog
            // contract) but do not nag — suppress the dialog until
            // a restart yields a new outcome. Polling continues.
            this._dismissedMissingFor = id;
            this._closeMissingDialog();
            return;
        }

        const opToken = (this._missingOpToken || 0) + 1;
        this._missingOpToken = opToken;
        let failed = false;
        let failureText = 'Operation failed';
        try {
            if (action === 'npx') {
                this._dismissedMissingFor = null;
                setBusy(true, 'Launching with npx…', 'dsh-missing-npx');
                await api('/api/instances/dsh/launch', {
                    method: 'POST',
                    body: JSON.stringify({ id, mode: 'npx' }),
                });
                setBusy(true, 'Restarting the instance…', 'dsh-missing-npx');
            } else {
                this._installConfirmFor = null;
                this._dismissedMissingFor = null;
                setBusy(true, 'Running npm install -g @deepseek-ai/dsh …', 'dsh-missing-install');
                const res = await api('/api/instances/dsh/install', {
                    method: 'POST',
                    body: JSON.stringify({ id }),
                });
                if (res && res.resolved_bin) {
                    setBusy(true, 'Installed: ' + res.resolved_bin + ' — restarting the instance…', 'dsh-missing-install');
                }
            }
            // Restart the failed instance with the new launch mode through
            // the unified operation helper (issue #167 T23): it owns the
            // pending identity, duplicate merging and selection of the
            // response's new server ID. Never select the old ID here.
            const result = typeof restartOperation === 'function'
                ? await restartOperation(id)
                : { ok: false, error: new Error('restartOperation unavailable') };
            if (result && result.ok) {
                this._closeMissingDialog();
                return;
            }
            failed = true;
            failureText = (result && result.error && (result.error.message || result.error)) || 'Operation failed';
        } catch (e) {
            failed = true;
            failureText = (e && (e.message || e)) || 'Operation failed';
        } finally {
            // Token check keeps an older operation's late settle from
            // clearing a newer operation's busy projection.
            if (this._missingOpToken === opToken) {
                setBusy(false);
                if (failed && errorEl) {
                    errorEl.textContent = failureText;
                    errorEl.hidden = !!(dlg && !dlg.open);
                }
            }
        }
    }
}

const dshRenderer = new DshWebRenderer();
window.registerRenderer('dsh-web', dshRenderer);

// Dialog bridge for the modal's inline onclick handlers (✕ and the
// cancel button). Both behave as a dismiss: the dialog stays closed
// while the background polling keeps watching for a recovery.
window.dshWebCloseMissingDialog = () => {
    dshRenderer._dismissedMissingFor = dshRenderer._dialogShownFor;
    dshRenderer._closeMissingDialog();
};
window.dshWebChooseMissingAction = (action) => dshRenderer._chooseMissingAction(dshRenderer._dialogShownFor || '', action);
