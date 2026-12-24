// OpencodeWebRenderer — manages the iframes + ready-wait polling for
// opencode-web instances.
//
// Behaviour:
//   - When activate() is called, show the iframe panel and hide the
//     PTY terminal container.
//   - Poll /api/instances/opencode?id=... every 500ms for the listening
//     address (host + port) until the backend reports it ready — the
//     backend ready timeout alone decides startup failure. While port
//     is empty, show a "starting..." placeholder so the user does not
//     see the 503 JSON body that the /__opencode/<id>/ proxy returns
//     when not ready.
//   - When port is non-empty, set iframe.src = data.iframe_src. The
//     iframe loads opencode's official web UI from the proxy and fills
//     the whole panel (no debug bar — the page owns its own status UI).
//     Frame loading then tracks only the iframe document (navigation
//     generation, PLAN §4.3); it never implies process failure.
//   - When the user switches tabs (deactivate), cancel the poll so
//     it doesn't leak; the next activate() starts a fresh poll.
//
// Keep-alive across tab switches (mirrors the reasonix web-frame fix):
//   - Each instance gets its own iframe element, cached in a Map
//     keyed by instance id. The iframe is never reset to about:blank
//     and its src is only assigned when the target actually changes
//     (dataset.instance / dataset.src guard, same as ensureWebFrame).
//   - Switching between two running opencode-web instances only
//     hides/shows their dedicated iframes — the loaded page (chat
//     draft, scroll, app state) survives even across different
//     instances, unlike the previous single shared iframe which had
//     to re-navigate (and therefore reload) on every cross-instance
//     switch.
//   - When the instance is stopped, its iframe is released (destroyed):
//     the backend is gone so there is no page state to keep, and this
//     avoids a dead iframe lingering in memory. A later start gets a
//     fresh instance id, so a fresh iframe is built lazily.
//
// Scope monitoring (WORKTREE-ISOLATION.md):
//   - Poll /api/instances/opencode/scope?id=... every ~1.5s for the
//     out-of-scope state the reverse proxy records, and render a
//     persistent warning bar ABOVE the iframe (not inside opencode's
//     DOM) when the instance has navigated away from its worktree.
//   - Listen for the injected hide script's postMessage
//     (mw-oc/hidden-report) and show a "hiding not effective" danger
//     bar when the opencode version/dom is out of the supported range.

// Unified main-panel ring icon family (2026-12-24 owner revision,
// docs/plans/fix-issue167/design/status-icon-family.png): every icon uses
// the same 36px box and 40 viewBox ring (r=16.25, stroke-width 3.6) and
// currentColor stroke with no background box. Only spinner carries a
// rotating class (paused under prefers-reduced-motion).
const OPENCODE_STATUS_ICON_SVG = {
    spinner: '<svg class="web-ring-spin" viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round"><path d="M20 3.75 A16.25 16.25 0 1 1 3.75 20"/></svg>',
    stopping: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><rect x="15" y="15" width="10" height="10" rx="1.2" fill="currentColor" stroke="none"/></svg>',
    stopped: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/></svg>',
    failed: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><path d="M13.5 13.5 L26.5 26.5 M26.5 13.5 L13.5 26.5"/></svg>',
    exited: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><path d="M12.5 20 H27.5 M22.5 14.5 L28 20 L22.5 25.5"/></svg>',
    unhealthy: '<svg viewBox="0 0 40 40" width="36" height="36" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="3.6" stroke-linecap="round" stroke-linejoin="round"><circle cx="20" cy="20" r="16.25"/><path d="M20 11.5 V20.5 M20 24.5 V25.5"/></svg>',
};

class OpencodeWebRenderer {
    constructor() {
        this._frames = new Map(); // instance id → iframe element
        // Points at the iframe of the instance the user is currently
        // viewing. Read (not captured) by the scope message listener to
        // filter which iframe's hidden-report drives the warning.
        // Lifecycle: set at the end of activate(); cleared to null by
        // deactivate(), cleanup(), destroyFrame() (when it removes the
        // current frame) and _pruneStaleFrames() (same condition).
        this._currentFrame = null;
        // instance id → last status syncStatus() observed, so the
        // poll-driven self-heal (issue #120) tears the panel down only
        // on ENTRY into the terminal bucket — see syncStatus().
        this._syncPrevStatus = new Map();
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
                const framesHost = panel && panel.querySelector('#opencode-frames');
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
        const panel = document.getElementById('opencode-panel');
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
        const framesHost = panel.querySelector('#opencode-frames');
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
        const ocPanel = document.getElementById('opencode-panel');
        const ocWarning = document.getElementById('opencode-scope-warning');

        if (termContainer) termContainer.style.display = 'none';
        if (ocPanel) ocPanel.hidden = false;

        // Drop iframes whose instance no longer exists (deleted).
        this._pruneStaleFrames();

        const inst = session.instance;
        // Re-baseline the sync gate on every activation (issue #120): the
        // prev this activation leaves behind must describe THIS instance in
        // its CURRENT status, so a stale prev from a previous activation can
        // never make the next syncStatus() tick re-fire the teardown.
        this._syncPrevStatus.set(session.id, inst ? inst.status : undefined);
        if (inst && this._isTerminalStatus(inst.status) && this._presentationFor(inst)) {
            this.teardownStopped(session);
            return;
        }
        if (inst && inst.status === 'stopped') {
            this.teardownStopped(session);
            return;
        }

        // Get (or lazily create) the iframe dedicated to THIS instance.
        const frame = this._frameFor(session.id, ocPanel);
        // Visibility is split in two, on purpose:
        //   - _showOnly(frame) turns OFF every OTHER instance's iframe
        //     (it never touches the active frame), so only one frame is
        //     on screen at a time while the rest keep their page state.
        //   - The branch below owns the ACTIVE frame's own hidden state:
        //     already-loaded page → show; first activation → hide until
        //     the poll resolves the port. Don't fold these together, or
        //     _showOnly would end up showing the active frame even when
        //     it hasn't navigated yet.
        this._showOnly(frame);

        if (frame.dataset.instance === session.id && frame.dataset.src && this._navStateFor(session.id) === 'ready') {
            // Already showing this instance's page — keep it alive.
            // Do NOT reset src (no about:blank) and do not navigate:
            // the page (chat draft, scroll, app state) survives the
            // tab switch. The poll below only re-navigates when the
            // resolved src actually changes.
            frame.hidden = false;
            this._hideLoading(ocPanel);
        } else if (frame.dataset.instance === session.id && frame.dataset.src && this._navStateFor(session.id) === 'loading') {
            frame.hidden = false;
            this._showLoading(ocPanel, {
                title: 'Loading interface…',
                lines: ['instance:  ' + session.id],
                showReload: false, reloadId: session.id,
            });
        } else {
            // First activation for this instance: hide until the poll
            // resolves the port, then navigate. Show the loading
            // overlay meanwhile (starting status keeps polling — the
            // instance appears automatically once the server is up).
            frame.hidden = true;
            if (!this._showPresentationLoading(ocPanel, inst)) {
                this._showLoading(ocPanel, {
                    lines: ['instance:  ' + session.id],
                });
            }
        }

        if (ocWarning) {
            ocWarning.hidden = true;
            ocWarning.textContent = '';
        }

        // Abort the previous instance's scope poll + message listener
        // before starting fresh ones, so switching instances does not
        // leak timers/listeners pointing at the old instance.
        this._stopScopeMonitoring();
        this._resetScopeState();
        this._currentFrame = frame;
        this._startPolling(session, ocPanel, frame);
        this._startScopeMonitoring(session, ocPanel, ocWarning);
        if (inst && this._presentationFor(inst)) this._showPresentationLoading(ocPanel, inst);
    }

    // teardownStopped — the single truth for what "this instance is
    // stopped" means for this renderer (issue #120). Called from
    // activate()'s stopped branch AND from syncStatus() when a refresh
    // tick observes the instance ENTER the terminal bucket: a stop
    // performed in another browser never changes this page's selection,
    // so activate() never re-runs and the embedded page would otherwise
    // stay alive and interactive forever.
    teardownStopped(session) {
        const ocPanel = document.getElementById('opencode-panel');
        const ocWarning = document.getElementById('opencode-scope-warning');
        // Stopped instance: the backend is gone and the embedded
        // page is dead — release its iframe (there is no page state
        // worth keeping) so it doesn't linger in the DOM eating
        // memory, and don't poll a dead server. A later start gets a
        // fresh instance id, so a fresh iframe is built lazily.
        this.destroyFrame(session.id);
        // Hide EVERY cached frame, not just the stopped one: switching
        // from a running opencode-web instance to this stopped one never
        // ran deactivate() (selectInstance only deactivates a DIFFERENT
        // renderer), so the previous instance's keep-alive iframe is
        // still visible and would stack half/half under the stopped
        // overlay (issue #96). Only the overlay should be on screen.
        this._showOnly(null);
        if (ocWarning) {
            ocWarning.hidden = true;
            ocWarning.textContent = '';
        }
        // Abort the ready-wait poll too (it would otherwise keep
        // hammering the dead server), then the
        // scope poll and its message listener.
        if (this._abort) this._abort.aborted = true;
        this._stopScopeMonitoring();
        this._resetScopeState();
        this._currentFrame = null;
        // Deliberate convergence (issue #120 review ruling): the whole
        // terminal bucket — stopped, failed and exited — lands on THIS
        // stopped placeholder, so activate() keeps its exact `'stopped'`
        // match ON PURPOSE: a directly-selected failed instance must keep
        // its own poll's flow (ready-wait),
        // and activate() re-baselines the sync gate with the current status,
        // so syncStatus never re-fires for it — no flicker. The failed /
        // exited entries that reach here through syncStatus carry their
        // reason instead: ONE extra line in the timeout overlay's format,
        // while a plain `stopped` activation keeps today's exact placeholder.
        const pres = this._presentationFor(session.instance);
        if (pres) {
            this._showPresentationLoading(ocPanel, session.instance);
            return;
        }
        const lines = ['instance:  ' + session.id];
        if (session.instance && session.instance.status && session.instance.status !== 'stopped') {
            lines.push('status:    ' + session.instance.status + (session.instance.last_error ? ' — ' + session.instance.last_error : ''));
        }
        this._showLoading(ocPanel, {
            title: 'opencode instance stopped',
            lines: lines,
        });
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
            if (this._presentationFor(inst)) this._showPresentationLoading(document.getElementById('opencode-panel'), inst);
            return;
        }
        const prevTerminal = classifyTerminal(prev);
        const enteringTerminalBucket = prev === undefined || prev === null || !prevTerminal;
        if (!enteringTerminalBucket) {
            if (this._presentationFor(inst)) this._showPresentationLoading(document.getElementById('opencode-panel'), inst);
            return;
        }
        // The instance object travels with the session so teardownStopped can
        // put the failure reason on the placeholder (activate() passes its own
        // session, this path only has the polled instance).
        this.teardownStopped({ id: inst.id, instance: inst });
    }

    deactivate() {
        if (this._abort) this._abort.aborted = true;
        this._stopScopeMonitoring();
        // Hide the current iframe when leaving the tab (the page state
        // survives — keep-alive is a visibility toggle, not a teardown).
        // Without this, switching worktrees/instances left the old
        // instance's page visible on an empty panel (cross-instance
        // "cross-talk" while the new instance is still starting).
        if (this._currentFrame) this._currentFrame.hidden = true;
        this._currentFrame = null;
        // Hide the panel itself: web-ui panels are mutually exclusive,
        // and leaving it visible would stack it with the next kind's
        // panel (half/half layout).
        const ocPanel = document.getElementById('opencode-panel');
        if (ocPanel) ocPanel.hidden = true;
    }

    cleanup() {
        if (this._abort) this._abort.aborted = true;
        this._stopScopeMonitoring();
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

    // Remove the cached iframe for one instance (called when the
    // instance is deleted). Kept separate from cleanup() so a single
    // deletion does not tear down other instances' live frames.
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

    _resetScopeState() {
        this._scopeAbort = null;
        this._onMessage = null;
        this._versionUnsupported = false;
        this._hiddenStatus = 'ok';
        this._scope = 'in-scope';
        this._scopeDir = '';
        this._cspAnchorMissing = false;
    }

    // Loading overlay — shared pattern for web-ui kinds. Shown while the
    // upstream server is starting (or after it stops); info lines show which
    // instance is being waited on and its connection status. Future web-ui
    // kinds can reuse #opencode-loading and these helpers.
    _ensureLoading(ocPanel) {
        if (!ocPanel) return null;
        let el = ocPanel.querySelector('#opencode-loading');
        if (!el) {
            el = document.createElement('div');
            el.id = 'opencode-loading';
            el.innerHTML =
                '<div class="opencode-loading-spinner"></div>\n' +
                '<div class="opencode-loading-title">Starting opencode server…</div>\n' +
                '<div class="opencode-loading-info"></div>';
            const frames = ocPanel.querySelector('#opencode-frames');
            if (frames) ocPanel.insertBefore(el, frames);
            else ocPanel.appendChild(el);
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
            iconSlot.id = 'opencode-status-icon';
            iconSlot.setAttribute('aria-hidden', 'true');
            iconSlot.hidden = true;
            const titleEl = el.querySelector('.opencode-loading-title');
            if (titleEl) el.insertBefore(iconSlot, titleEl);
            else el.appendChild(iconSlot);
        }
        let bannerDesc = el.querySelector('.web-banner-desc');
        if (!bannerDesc) {
            bannerDesc = document.createElement('div');
            bannerDesc.className = 'web-banner-desc';
            bannerDesc.hidden = true;
            bannerDesc.textContent = '';
            const infoEl = el.querySelector('.opencode-loading-info');
            if (infoEl) el.insertBefore(bannerDesc, infoEl);
            else el.appendChild(bannerDesc);
        }
        return el;
    }

    _showLoading(ocPanel, info) {
        const el = this._ensureLoading(ocPanel);
        if (!el) return;
        if (info) {
            if (typeof info.title === 'string') el.querySelector('.opencode-loading-title').textContent = info.title;
            const infoEl = el.querySelector('.opencode-loading-info');
            if (infoEl && Array.isArray(info.lines)) infoEl.textContent = info.lines.join('\n');
            const reloadBtn = el.querySelector('.web-loading-reload');
            if (reloadBtn) {
                reloadBtn.hidden = !info.showReload;
                if (info.showReload && info.reloadId) {
                    const renderer = this;
                    const panel = ocPanel;
                    reloadBtn.onclick = () => renderer.reloadFrame(info.reloadId, panel);
                }
            }
        }
        // Shared presentation passes an explicit `icon` key ('spinner' or a static
        // ring-family key or 'none') and uses ONLY the unified .web-status-icon slot;
        // legacy hosts without an `icon` key keep their original spinner element.
        const isSharedIcon = !!(info && Object.prototype.hasOwnProperty.call(info, 'icon'));
        const iconKey = isSharedIcon && OPENCODE_STATUS_ICON_SVG[info.icon] ? info.icon : '';
        const iconEl = el.querySelector('.web-status-icon');
        if (iconEl) {
            if (iconKey) {
                iconEl.dataset.icon = iconKey;
                if (iconEl.dataset.iconKey !== iconKey) {
                    iconEl.dataset.iconKey = iconKey;
                    iconEl.innerHTML = OPENCODE_STATUS_ICON_SVG[iconKey];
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
        const infoBlock = el.querySelector('.opencode-loading-info');
        if (bannerDesc) {
            const descText = isCompactShared && info && typeof info.bannerDesc === 'string' ? info.bannerDesc : '';
            bannerDesc.textContent = descText;
            bannerDesc.hidden = !descText;
        }
        if (infoBlock) infoBlock.hidden = isCompactShared ? !String(infoBlock.textContent || '').trim() : false;
        el.dataset.bannerTone = isCompactShared && info && info.bannerTone ? String(info.bannerTone) : '';
        const spinnerEl = el.querySelector('.opencode-loading-spinner');
        if (spinnerEl) spinnerEl.hidden = isSharedIcon ? true : !!(info && info.spinner === false);
        el.hidden = false;
    }

    _hideLoading(ocPanel) {
        const el = ocPanel && ocPanel.querySelector('#opencode-loading');
        if (el) {
            el.hidden = true;
            const bd = el.querySelector('.web-banner-desc');
            if (bd) { bd.textContent = ''; bd.hidden = true; }
        }
    }

    // Get or create the iframe dedicated to this instance. Each
    // instance keeps its own element so cross-instance switches are
    // pure show/hide (no src reassignment, no reload).
    _frameFor(id, ocPanel) {
        if (!this._frames) this._frames = new Map();
        let frame = this._frames.get(id);
        if (!frame || !frame.isConnected) {
            frame = document.createElement('iframe');
            frame.className = 'opencode-frame';
            frame.setAttribute('sandbox', 'allow-scripts allow-same-origin allow-forms allow-popups');
            frame.dataset.instance = '';
            frame.dataset.src = '';
            frame.hidden = true;
            const host = ocPanel && ocPanel.querySelector('#opencode-frames');
            (host || ocPanel).appendChild(frame);
            this._frames.set(id, frame);
        }
        return frame;
    }

    // Hide every cached iframe except the active one (and drop any that
    // were detached from the DOM). The active frame's visibility is
    // decided by the caller.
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

    // Drop cached iframes whose instance is no longer present in state
    // (e.g. after the user deletes an opencode-web instance). Runs on every
    // activate(); it is O(cached frames × state.instances) but both are tiny
    // (a handful of instances), so the full scan is fine. If instance counts
    // ever grow into the hundreds, switch to a dirty-flag instead.
    _pruneStaleFrames() {
        if (!this._frames) return;
        const instances = (window.state && window.state.instances) || [];
        const live = new Set(instances.filter(i => i.kind === 'opencode-web').map(i => i.id));
        const activeId = window.state && window.state.activeInst;
        for (const [id, frame] of this._frames) {
            // Never drop the currently-active instance's frame, even if a
            // transient state update makes it look absent — dropping it
            // would force the next activate() to rebuild the iframe and
            // reload a running instance.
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

    _startPolling(session, ocPanel, frame) {
        if (this._abort) this._abort.aborted = true;
        const abort = { aborted: false };
        this._abort = abort;

        const id = session.id;
        const POLL_MS = 500;

        const tick = async () => {
            if (abort.aborted) return;
            // Issue #143 T24: the credential is proven dead. This loop uses a
            // bare fetch AND its success branch navigates the iframe (the
            // renderer's "auto-recovery dial"), so once the latch is set it
            // must do neither: no request charged against the per-IP auth
            // limiter, no new iframe navigation against a dead session. Same
            // stop signal #137 put on the scope poll below. The only recovery
            // is the full page load after a re-login, whose fresh activate()
            // builds a fresh iframe and a fresh poll.
            if (window.state && window.state.authExpired === true) return;
            // Issue #167 T24 (§4.5): the backend ready timeout is the only
            // startup-failure verdict. While the backend still reports
            // starting, keep waiting and let the shared presentation
            // (created_at) render the status lines — never fabricate a
            // frontend "Startup timed out" failure here.
            try {
                const resp = await fetch('/api/instances/opencode?id=' + encodeURIComponent(id));
                if (abort.aborted) return;
                // T24 rework F1: the revoke can land WHILE this request is in
                // flight. What comes back is a dial instruction (frame.src =
                // data.iframe_src), so the latch is re-asked after the await
                // and before any navigation: the late answer is dropped.
                if (window.state && window.state.authExpired === true) return;
                if (resp.ok) {
                    const data = await resp.json();
                    if (data.port) {
                        // Record version support (advisory): only warn when a
                        // version was actually probed and is out of range.
                        this._versionUnsupported = !!(data.version && !data.version_supported);
                        this._refreshWarning(document.getElementById('opencode-scope-warning'));
                        if (frame) {
                            // Only navigate when the target changes
                            // (same guard as reasonix ensureWebFrame):
                            // assigning the same src would reload the
                            // embedded page and lose its state on every
                            // tab switch. The dataset persists across
                            // deactivate()/activate() cycles, so switching
                            // back to a running instance keeps the loaded
                            // page alive. Since T25 the only browser
                            // credential is the HttpOnly main lease cookie,
                            // which this same-origin relative src carries by
                            // itself: page JS reads no token and none goes
                            // into the iframe URL.
                            const src = data.iframe_src;
                            if (frame.dataset.instance !== id || frame.dataset.src !== src) {
                                // New navigation generation: reset to
                                // loading before assigning the new src;
                                // the frame readies only on its load.
                                this._beginNavigation(id, frame, ocPanel, () => {
                                    frame.dataset.instance = id;
                                    frame.dataset.src = src;
                                    frame.src = src;
                                    frame.hidden = false;
                                });
                            } else {
                                if (this._navStateFor(id) === 'ready') {
                                    frame.hidden = false;
                                    this._hideLoading(ocPanel);
                                } else if (!this._presentationFor(((window.state && window.state.instances || []).find((entry) => entry && entry.id === id) || null))) {
                                    frame.hidden = false;
                                }
                            }
                        }
                        if (typeof window.renderInstanceStatusPanel === 'function') window.renderInstanceStatusPanel();
                        return;
                    }
                }
            } catch (e) {
                // network blip; continue polling
            }
            // Elapsed/status lines come only from the shared presentation
            // (created_at), never from an activation-local startedAt.
            if (window.state && window.state.activeInst === id && this._currentFrame === frame) {
                const live = (window.state.instances || []).find((entry) => entry && entry.id === id);
                if (live && this._presentationFor(live)) this._showPresentationLoading(ocPanel, live);
            }
            setTimeout(tick, POLL_MS);
        };
        tick();
    }

    _startScopeMonitoring(session, ocPanel, ocWarning) {
        // Hidden-report from the injected hide script (iframe → parent).
        this._onMessage = (event) => {
            const d = event && event.data;
            if (!d || d.type !== 'mw-oc/hidden-report') return;
            // Only trust same-origin senders (the iframe is same-origin);
            // ignore forged messages from other tabs / third-party iframes.
            if (event.origin !== window.location.origin) return;
            // Ignore reports from OTHER instances' iframes — they are all
            // same-origin, so only the currently-active frame's page state
            // should drive the warning. _currentFrame is read at event time
            // (not captured), so it always points at the instance the user
            // is looking at.
            if (!this._currentFrame || event.source !== this._currentFrame.contentWindow) return;
            this._hiddenStatus = d.status || 'ok';
            this._refreshWarning(ocWarning);
        };
        window.addEventListener('message', this._onMessage);

        // Poll the reverse proxy's out-of-scope state.
        const abort = { aborted: false };
        this._scopeAbort = abort;
        const id = session.id;
        const tick = async () => {
            if (abort.aborted) return;
            // Issue #137: the main page reported the credential dead. This
            // polls with a bare fetch (not window.api), so it has to honour
            // the same single stop flag itself — ~40 req/min against the
            // 20/min auth limiter would trip 429 in ~30s. Re-activation after
            // re-login starts a fresh poll.
            if (window.state && window.state.authExpired === true) {
                this._stopScopeMonitoring();
                return;
            }
            // Self-stop (issue #120): the backend answers 200 for a
            // stopped instance forever, so the poll must watch the
            // instance status itself. Gone or terminal → clear the
            // warning bar (no residue over the stopped placeholder),
            // detach the hidden-report message listener (symmetric with
            // the poll being dead forever; idempotent when the normal
            // teardownStopped flow already ran) and do NOT reschedule.
            const inst = window.state && window.state.instances
                ? window.state.instances.find(i => i.id === id)
                : null;
            const terminalNow = !inst || (typeof window.isInstanceTerminalStatus === 'function'
                ? window.isInstanceTerminalStatus(inst.status)
                : !(inst.status === 'running' || inst.status === 'unhealthy'
                    || inst.status === 'starting' || inst.status === 'stopping'));
            if (terminalNow) {
                if (ocWarning) {
                    ocWarning.hidden = true;
                    ocWarning.textContent = '';
                }
                this._stopScopeMonitoring();
                return;
            }
            try {
                const resp = await fetch('/api/instances/opencode/scope?id=' + encodeURIComponent(id));
                if (abort.aborted) return;
                if (resp.ok) {
                    const data = await resp.json();
                    this._scope = data.scope || 'in-scope';
                    this._scopeDir = data.directory || '';
                    this._cspAnchorMissing = !!data.csp_anchor_missing;
                    this._refreshWarning(ocWarning);
                }
            } catch (e) {
                // network blip; keep last state
            }
            setTimeout(tick, 1500);
        };
        tick();
    }

    _stopScopeMonitoring() {
        if (this._scopeAbort) this._scopeAbort.aborted = true;
        this._scopeAbort = null;
        if (this._onMessage) {
            window.removeEventListener('message', this._onMessage);
            this._onMessage = null;
        }
    }

    _refreshWarning(ocWarning) {
        if (!ocWarning) return;
        // 1. Hiding not effective (version/dom/CSP out of range) — highest priority.
        if (this._versionUnsupported || this._cspAnchorMissing || (this._hiddenStatus && this._hiddenStatus !== 'ok')) {
            ocWarning.hidden = false;
            ocWarning.classList.add('opencode-warning-danger');
            ocWarning.textContent = '⚠ opencode web UI version is too new or its structure changed — the switch-entry hiding may not be effective. Upgrade myworktree or use a supported version (1.18.x)';
            return;
        }
        // 2. Out of scope (proxy observed a directory != worktree).
        if (this._scope === 'out-of-scope' || this._scope === 'cross-project') {
            ocWarning.hidden = false;
            ocWarning.classList.remove('opencode-warning-danger');
            ocWarning.textContent = '⚠ opencode has left the worktree scope' + (this._scopeDir ? ': ' + this._scopeDir : '');
            return;
        }
        // 3. Normal.
        ocWarning.hidden = true;
        ocWarning.textContent = '';
    }
}

window.registerRenderer('opencode-web', new OpencodeWebRenderer());
