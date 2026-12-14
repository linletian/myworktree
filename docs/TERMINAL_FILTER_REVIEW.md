# Terminal Filter Implementation Guide

**Date**: 2026-03-13  
**Status**: Production Ready  
**Related Documents**: `TERMINAL_IO_ANALYSIS.md`, `ARCHITECTURE.md`

---

## Executive Summary

This document describes the final solution for handling terminal query responses in myworktree. After extensive testing, we found that xterm.js **does send** query responses through `term.onData()`, contradicting earlier assumptions.

### Solution Status: ✅ Working

| Component | Location | Status | Purpose |
|-----------|----------|--------|---------|
| Backend `redact.go` | Log output | **DISABLED** | Protect TUI programs |
| Frontend `term.onData()` | Input path | **ENABLED** | Filter xterm.js responses |
| Frontend state machine | Focus check | **ENABLED** | Prevent early focus |
| Frontend `loadLog()` | Log loading | **ENABLED** | Filter historical logs |
| Frontend WebSocket | Real-time data | **ENABLED** | Filter real-time data |

---

## 1. Problem Analysis

### 1.1 Original Issue

After merging develop branch, two problems appeared:
1. **TUI display corruption** - Terminal programs (opencode, etc.) displayed incorrectly
2. **Anomalous strings on instance switch** - Strings like `11;rgb:...`, `1;2c`, `;1R` appeared when switching instances

### 1.2 Root Causes

#### Issue 1: TUI Corruption

**Cause**: Backend `controlSeqRemnant` regex in `redact.go` filtered mouse events and cursor position reports from TUI program output.

**Example**: `35;107;1M` (mouse event) was removed, corrupting TUI state.

**Solution**: Disable backend filtering to preserve TUI control sequences.

#### Issue 2: Anomalous Strings

**Cause**: When PTY output contains terminal queries (OSC 11, DA, CPR, etc.), xterm.js generates responses and emits them through `term.onData()`. If a response arrives after the requesting TUI has exited, bash/readline can redraw it as visible text or a bare fragment.

**Example Flow**:
```
User switches toinstance → xterm.js gets focus → sends OSC 11 query
xterm.js generates response → calls onData callback → sendsto PTY
PTY/shell receives response → displays as garbage text
```

**Key Discovery**: The earlier assumption that "xterm.js responses don't go through onData" was **incorrect**. Testing confirmed that responses ARE sent through `term.onData()`.

---

## 2. Architecture

### 2.1 Data Flow

```
┌─────────────────────────────────────────────────────────────────┐
│                      Terminal Data Paths                        │
├─────────────────────────────────────────────────────────────────┤
│
│  [User Keystrokes]                                               │
│       │                                                         │
│       ▼                                                         │
│  term.onData() ─────┬────► isTerminalQueryResponse()? ─────┐   │
│       │         │              │                           │   │
│       │         │              ├─ YES► RETURN (filter out) │   │
│       │         │              │                           │   │
│       │         │              └─ NO► Continue             │   │
│       │         │                                          │   │
│       │         └──────► ttySocket.send() ──────► PTY      │   │
│       │                                                     │   │
│  [xterm.js Query Responses]                                  │   │
│       │         (These ARE filtered!)                      │   │
│       │                                                     │   │
│  [TUI Program Output]                                         │   │
│       │                                                     │   │
│       ▼                                                     │   │
│  PTY → pumpLogs() → [NO FILTERING] → WebSocket              │   │
│                                     │                        │   │
│                                     ▼                        │   │
│  [Log Loading - loadLog/loadLogSince/WebSocket]             │   │
│       │                                                     │   │
│       ▼                                                     │   │
│  sanitizeTerminalOutput() ──► term.write()                        │   │
│       │                                                     │   │
│       └──► Filter out anomalous strings from logs          │   │
│                                                             │   │
└─────────────────────────────────────────────────────────────────┘
```

### 2.2 Filter Locations

| Function | Path | Filters | Why |
|----------|------|---------|-----|
| `isTerminalQueryResponse()` | Input (`onData`) | xterm.js responses | Prevent responses from being sent to PTY |
| `sanitizeTerminalOutput()` | Log loading | Historical garbage | Clean up stored logs |
| `sanitizeTerminalOutput()` | WebSocket | Real-time garbage | Clean up live data |

---

## 3. Implementation Details

### 3.1 Frontend Input Filter

**Location**: `internal/ui/static/index.html` - `term.onData()` callback

```javascript
term.onData(data => {// Filter xterm.js auto-generated query responses
    if (isTerminalQueryResponse(data)) {
        // console.debug('Filtered terminal response:', data.length, 'bytes');
        return;
    }
    // ... send toWebSocket
});
```

**Regex Patterns**:

```javascript
function isTerminalQueryResponse(data) {
    if (!data || data.length < MIN_RESPONSE_LENGTH || data.charCodeAt(0) !== 0x1b) return false;
    if (/^\x1b\[\??;?\d+(?:;\d+)?R$/.test(data)) return true;
    if (/^\x1b\[\?[\d;]+c$/.test(data)) return true;
    if (/^\x1b\[\?[\d;]*\$y$/.test(data)) return true;
    if (/^\x1b\](?:4;\d+|10|11|12);rgb:[0-9a-fA-F]{1,4}\/[0-9a-fA-F]{1,4}\/[0-9a-fA-F]{1,4}(?:\x07|\x1b\\)$/.test(data)) return true;
    if (/^\x1bP(?:0\$r|1\$r[^\x1b]*)\x1b\\$/.test(data)) return true;
    return false;
}
```

### 3.2 Frontend Log Filter

**Location**: `loadLog()`, `loadLogSince()`, WebSocket `onmessage`

```javascript
// Filter function applied to all log content
function sanitizeTerminalOutput(text) {
    if (!text) return "";
    // DECSET 1007 is a separate product behaviour, not a response filter.
    text = text.replace(/\x1b\[\?1007h/g, '');
    text = text.replace(/\x1b\]11;[^\x07\x1b]*(?:\x07|\x1b\\)/g, '');
    text = text.replace(/\x1b\]4;[^\x07\x1b]*(?:\x07|\x1b\\)/g, '');
    text = text.replace(/\x1b\](?:\d+;)?rgb:[^\x07\x1b\r\n]+(?:\x07|\x1b\\)/g, '');
    text = text.replace(/\x1b\[\??\d+(?:;\d+)*\$y/g, '');
    text = text.replace(/\x1b\[\?[\d;]+c/g, '');
    text = text.replace(/\x1b\[\??;?\d+(?:;\d+)?R/g, '');
    return text;
}
```

### 3.3 Backend Filter - DISABLED

**Location**: `internal/redact/redact.go`

```go
func Text(s string) string {
    s = skPattern.ReplaceAllString(s, "sk-REDACTED")
    s = bearerPattern.ReplaceAllString(s, "Bearer REDACTED")
    // DISABLED: Breaks TUI programs
    // s = controlSeqRemnant.ReplaceAllString(s, "")
    return s
}
```

**Why Disabled**: TUI programs send legitimate control sequences for cursor positioning, mouse events, etc. Backend filtering removes these, corrupting the display.

### 3.4 State Machine

**Location**: `internal/ui/static/index.html` - `connectTTY()`, `focusTerminalIfPossible()`

```javascript
// Prevent focus before WebSocket is ready
function focusTerminalIfPossible() {
    if (!term) return;
    if (!windowHasFocus) return;
    if (openDialogs.size > 0) return;
    if (!state.activeInst) return;
    if (ttyState !== 'READY') return;  // CRITICAL: Only focus when ready
    // ...
    term.focus();
}
```

**Purpose**: Prevent xterm.js from sending query sequences before WebSocket is ready.

---

## 4. Response Types Handled

| Type | Format | Example | Source |
|------|--------|---------|--------|
| OSC 11 Background | `ESC]11;rgb:R/G/B ST` | `ESC]11;rgb:0b0b/1010/2020 ESC\` | xterm.js colour query |
| OSC 4 Palette | `ESC]4;N;rgb:R/G/B ST` | `ESC]4;0;rgb:2e2e/3434/3636 ESC\` | xterm.js colour query |
| Device Attributes | `ESC[?1;2c` | `ESC[?1;2c` | xterm.js DA query |
| DEC Private Mode | `ESC[?2027;0$y` | `ESC[?2027;0$y` | xterm.js mode query |
| Cursor Position | `ESC[row;columnR` | `ESC[35;107R` | xterm.js CPR |

---

## 5. Key Findings - What Changed

### 5.1 Previous Understanding (WRONG)

> xterm.js responses are written to display buffer via `term.write()`, not sent back through `onData`.

**Reality**: xterm.js DOES send responses through `term.onData()` callback.

### 5.2 Previous Understanding (WRONG)

> `term.onData()` handles user keystrokes only.

**Reality**: `term.onData()` handlesBOTH user keystrokes AND xterm.js responses.

### 5.3 Previous Understanding (CORRECT)

> Backend filtering should only remove residues (without ESC prefix).

**Reality**: This is still true, but we disabled backend filtering entirely because it was too aggressive and broke TUI programs.

---

## 6. Trade-offs

### 6.1 Byte-identical User Input

**Problem**: Public `term.onData()` exposes only a string, so a user paste that is byte-for-byte a complete automatic response cannot be distinguished from that response.

**Current boundary**: Queries such as `ESC[c`, OSC titles, DCS requests and lowercase DECSTBM pass through. Only the complete response families listed above are filtered.

### 6.2 False Positives

**Issue #163**: Bare shapes such as `11R`, `1;2c` and `rgb:...` were previously filtered from both output and whole input chunks. Those rules also removed readline remnants, but the same bytes can be ordinary text, so no output-side regex can separate the two.

**Mitigation**: Bare shapes now always pass. Output rules require complete ESC-prefixed sequences, OSC rules require BEL/ST, and input rules match the whole chunk case-sensitively. This removes the ordinary-text false positives without claiming to solve the byte-identical full-response collision. Output filtering remains chunk-local: an OSC response split before BEL/ST is preserved across both writes, not partially stripped or buffered.

---

## 7. Testing Checklist

### 7.1 TUI Programs

- [ ] opencode CLI displays correctly
- [ ] vim/nano displays correctly
- [ ] htop displays correctly
- [ ] Mouse events work in TUI programs

### 7.2 Instance Switching

- [ ] Switch between running instances - no anomalous strings
- [ ] Switch to stopped instances - no anomalous strings
- [ ] Switch between multiple stopped instances - no anomalous strings

### 7.3 Edge Cases

- [ ] User types ESC sequences manually - handled gracefully
- [ ] Bare small-coordinate text such as `11R` / `1;1R` - preserved
- [ ] Complete CPR with small coordinates - still filtered by the unchanged automatic-response policy
- [ ] Array notation `[1;2;3]` - not filtered

---

## 8. Related Documents

- `ARCHITECTURE.md` §5 - Terminal Protocol Timing Specification
- `TERMINAL_IO_ANALYSIS.md` - Terminal I/O architecture
- `TERMINAL_TEST_CASES.md` - Test cases for terminal behavior