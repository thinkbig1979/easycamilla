# **CamillaDSP desktop controller — application specification**

**Version:** 0.1\
**Status:** Initial product and technical specification\
**Technology direction:** Go + GoWaku\
**Primary platform:** Linux desktop initially\
**Audio engine:** CamillaDSP\
**Application role:** Configuration management, filter editing, visualisation and live processing control.

## **1. Product definition**

The application is a native desktop control surface for CamillaDSP. It makes configuring, inspecting and experimenting with digital audio processing easier without replacing CamillaDSP or the user's preferred audio player.

The user's existing audio player remains responsible for playback. Audio continues to travel through the configured CamillaDSP pipeline.

The application must make it easy to:

- Import and inspect existing CamillaDSP configurations.
- Understand the actual signal-processing pipeline.
- Manage native CamillaDSP filters and filter groups.
- Inspect and edit filter parameters.
- Visualise individual and combined filter responses.
- Toggle correction bypass while listening.
- Compare alternative correction filter sets.
- Validate and safely apply configuration changes.
- Diagnose connection, device and configuration problems.

The application is not an audio player, DSP engine or room-measurement application.

## **2. Core product principles**

1. **CamillaDSP remains authoritative for audio processing.** The application controls and configures it rather than implementing a second DSP engine.
2. **Preserve existing configurations.** Importing a configuration must not silently restructure or discard settings.
3. **Show what is actually running.** The UI must distinguish defined filters from filters that are referenced by the active pipeline.
4. **Make bypass safe.** Correction bypass must not inadvertently disable crossovers, routing, speaker protection or other essential processing.
5. **Separate saved and runtime state.** A temporary listening experiment must not accidentally overwrite the user's saved configuration.
6. **Keep the everyday workflow simple.** Advanced configuration details should remain available without dominating the main interface.

## **2. Important CamillaDSP integration detail**

The bypass design should use CamillaDSP's own pipeline controls rather than trying to implement a separate audio-processing layer.

CamillaDSP's pipeline consists of ordered steps that reference separately defined filters, mixers and processors. Pipeline steps support a `bypassed` property, and the WebSocket API supports configuration patches and validation. This gives us a practical foundation for changing processing state at runtime.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://www.camilladsp.com\&sz=32)

camilladsp.com+1



There is one important safety constraint: bypassing a mixer or other topology-changing step can break channel counts. The application must therefore classify pipeline steps and only offer correction bypass for explicitly designated, safe filter steps.&#x20;

[image](https://www.google.com/s2/favicons?domain=https://www.camilladsp.com\&sz=32)

camilladsp.com



The application should use the WebSocket API for live control, including reading the active configuration, checking the engine version, validating changes and applying patches. It should not depend on editing the YAML file behind a running CamillaDSP process.

## **3. Application navigation and screens**

### **3.1 Overview**

The Overview screen is the normal landing page.

It should answer three questions immediately:

- Is CamillaDSP running and connected?
- Is the expected configuration active?
- Is correction currently enabled or bypassed?

**Primary elements**

| Element              | Behaviour                                                      |
| -------------------- | -------------------------------------------------------------- |
| Connection status    | Connected, disconnected, reconnecting or error                 |
| Engine version       | Detected CamillaDSP version                                    |
| Active configuration | Name and source path                                           |
| Processing status    | Running, paused, idle or unavailable, as exposed by the engine |
| Audio format         | Sample rate, format and channel information where available    |
| Correction bypass    | Prominent on/off control                                       |
| Active filter set    | Name of selected correction set                                |
| Configuration status | Clean, modified or externally changed                          |

The global correction bypass should be the most prominent control.

When enabled, the UI should clearly say **Correction bypassed** rather than simply showing a disabled switch. The user should never have to infer whether correction is active.

### **3.2 Filter sets**

This screen manages the correction configurations available to the user.

A filter set is an application-level grouping of CamillaDSP filter definitions and their pipeline references. It is not necessarily a native CamillaDSP object.

Each filter set should contain:

- Name and description.
- Filters included in the set.
- Channel assignments.
- Pipeline positions.
- Enabled state for each assigned filter.
- Associated FIR coefficient files, where applicable.
- Whether the set is currently active.
- Whether it is eligible for safe bypass and A/B comparison.

The screen should distinguish:

- Defined filters that are not currently used.
- Filters referenced by the active pipeline.
- Filters belonging to the selected correction set.
- Filters currently bypassed.

It must not imply that a filter definition is active merely because it exists in the YAML configuration.

### **3.3 Filter editor**

The editor should be native-first: it understands CamillaDSP's filter definitions and exposes parameters appropriate to each filter type.

Initial supported types:

| Filter type | Initial editor support                                   |
| ----------- | -------------------------------------------------------- |
| Biquad      | Full parameter editing                                   |
| BiquadCombo | Full parameter editing and constituent filter inspection |
| DiffEq      | Parameter inspection and editing                         |
| Conv        | FIR file reference, metadata and inspection              |
| Gain        | Gain value                                               |
| Delay       | Delay value and units                                    |
| Dither      | Type and parameters                                      |

For biquad filters, provide suitable controls for common filter types:

- Peaking.
- Low-pass.
- High-pass.
- Low shelf.
- High shelf.
- Notch.
- All-pass.
- Other types supported by the installed CamillaDSP version.

For each filter, show:

- Name and type.
- Parameters.
- Channel assignments.
- Pipeline position.
- Enabled/bypassed state.
- Description.
- Source definition.

The editor should use type-specific forms rather than a generic collection of unlabelled YAML fields.

An advanced view can expose the original native definition for inspection.

### **3.4 Filter visualisation**

Visualisation is an important part of the application, not just decoration.

The filter editor should show:

- Individual magnitude response.
- Combined magnitude response for a selected filter group.
- Combined response per channel.
- Phase response where relevant.
- Filter parameters alongside the graph.

For FIR filters, additionally show:

- Coefficient file.
- Number of taps.
- Sample rate, where known.
- Impulse response.
- Magnitude response.
- Phase response.
- Group delay, where calculable.
- File availability and integrity status.

The response graph should update when filter parameters change, before applying the changes to the running engine.

The application should clearly distinguish a calculated response from a measurement of the actual loudspeaker and room. It is a representation of the configured filters, not a room measurement.

### **3.5 System**

The System screen covers the underlying CamillaDSP configuration.

It should provide read-only inspection initially, followed by controlled editing.

**Sections**

- Capture device.
- Playback device.
- Audio backend.
- Channel counts and channel mapping.
- Sample rates and resampling.
- Pipeline sequence.
- Mixers.
- Processors.
- Filters and their references.
- FIR coefficient paths.
- Buffer and chunk settings.
- WebSocket connection details.
- Engine version and capabilities.

The user should be able to inspect the full pipeline in its actual execution order.

An advanced configuration view should expose the original YAML, with syntax highlighting and validation feedback.

## **4. Correction bypass and A/B comparison**

This is the most important functional part of the application. It needs to be designed as a reliable runtime operation, not just a UI switch.

### **4.1 Global correction bypass**

The global bypass control applies to a designated set of correction filters, not to the entire CamillaDSP pipeline.

Example:

| Pipeline component  | Global correction bypass |
| ------------------- | ------------------------ |
| Input device        | Unchanged                |
| Input mixer         | Unchanged                |
| Input gain          | Unchanged                |
| Room correction PEQ | Bypassed                 |
| Room correction FIR | Bypassed                 |
| Crossover           | Unchanged                |
| Speaker protection  | Unchanged                |
| Output gain         | Unchanged                |
| Output device       | Unchanged                |

The application must not decide that a filter is a correction filter merely because it is a biquad or convolution filter. The user must explicitly designate which filters belong to the correction group.

**Expected behaviour**

- Bypass OFF: designated correction filters run normally.
- Bypass ON: designated correction filters are bypassed.
- Toggle back OFF: the previous enabled state is restored.
- Other pipeline stages remain untouched.
- The active saved configuration remains unchanged.

### **4.2 Safe bypass eligibility**

Before enabling global bypass, the application should analyse the pipeline.

A correction group is eligible only if:

1. Its members can be identified unambiguously in the active pipeline.
2. Every member is a supported filter step.
3. Bypassing those steps does not alter the pipeline's channel topology.
4. The application can preserve and restore their previous bypass states.
5. The running engine supports the required operation.

If these conditions are not met, the application should explain why bypass is unavailable rather than attempt a potentially unsafe change.

### **4.3 Runtime implementation**

The preferred implementation is to use CamillaDSP's WebSocket API to patch the `bypassed` properties of the designated pipeline steps.

The application should:

1. Read the current active configuration.
2. Identify the pipeline steps belonging to the correction group.
3. Record their existing bypass states.
4. Construct a minimal configuration patch.
5. Apply the patch.
6. Confirm the result by reading back the active configuration.
7. Update the UI only after confirmation.

This avoids replacing the entire configuration just to toggle correction.

The original state must be retained so that switching bypass off restores the correct values rather than blindly setting every filter to enabled.

The application should also handle external changes. If another controller modifies the running configuration, the application must detect that its assumptions may be stale and re-evaluate the bypass operation.

### **4.4 A/B comparison**

The first version should support two comparison modes:

**Mode A — Correction on/off**

- A: correction enabled.
- B: correction bypassed.
- One toggle switches between them.

**Mode B — Alternative correction sets**

- A: current correction set.
- B: alternative correction set.
- Switching changes the active correction configuration while preserving the rest of the pipeline.

For the initial implementation, alternative sets should be restricted to compatible filter groups with identical channel assignments and compatible pipeline positions.

The application should not initially attempt to construct parallel processing paths. That would add complexity, duplicate processing load and introduce latency-alignment concerns.

A configuration switch may cause a brief interruption depending on the changes involved. The application must not promise gapless switching until it has been demonstrated on the target setup.

### **4.5 Listening-oriented controls**

The A/B interface should be deliberately simple:

- Clearly labelled A and B states.
- Current selection visible at all times.
- A keyboard shortcut for switching.
- A clear indication when the change has been applied.
- An optional automatic return to the original state when the application closes.

The last behaviour should be configurable. The default should be to restore the saved, non-experimental state when reconnecting or closing the application if the runtime configuration is known to have been changed by the application.

Level matching can be considered later. It should not be assumed that bypassing filters leaves output level unchanged.

## **5. Configuration import and management**

### **5.1 Importing**

The application must support importing existing CamillaDSP YAML configuration files.

Import should:

1. Read the original YAML.
2. Parse the complete configuration.
3. Identify the CamillaDSP version where possible.
4. Extract filter definitions.
5. Extract pipeline references and execution order.
6. Resolve channel assignments.
7. Identify mixers and processors.
8. Resolve referenced coefficient files.
9. Report missing files and unsupported definitions.
10. Build the application-level model without changing the original file.

Importing should not require the user to rebuild their existing pipeline.

### **5.2 Native configuration preservation**

This is an important architectural requirement.

The application should preserve:

- Original configuration fields.
- Unknown or not-yet-supported filter types.
- Comments where practical.
- Original file paths and references.
- Unmodified sections of the YAML.

A user should be able to import a configuration containing features the application does not yet understand, inspect the supported parts and still retain the original configuration.

Do not convert the entire configuration into a simplified internal representation and then regenerate it from scratch. That risks losing settings or changing behaviour.

Instead, use a loss-minimising configuration representation that retains the original YAML structure and makes targeted edits.

### **5.3 Saving and applying**

There should be a clear distinction between:

- **Imported configuration:** the source file.
- **Working configuration:** the current in-app edits.
- **Running configuration:** what CamillaDSP is actually processing.
- **Saved configuration:** the user's persistent version.

The application should offer:

- Save.
- Save as.
- Validate.
- Apply to CamillaDSP.
- Revert unsaved changes.
- Restore previous saved version.

Before applying changes, the application should validate the configuration using CamillaDSP's own validation API where available.

The original configuration should be backed up before an application-initiated persistent modification.

### **5.4 FIR coefficient files**

FIR coefficient files are external dependencies and must be treated as first-class assets.

The application should:

- Resolve relative and absolute paths.
- Detect missing coefficient files.
- Display file metadata.
- Allow users to inspect the file reference.
- Avoid moving or renaming files without explicit instruction.
- Warn before changing a coefficient file used by the active configuration.

The application should calculate a checksum when useful, so it can detect when a referenced file has changed outside the application.

## **6. Technical architecture**

### **6.1 Overall architecture**

The application should be a native Go application with a clear separation between the UI, configuration model and CamillaDSP integration.

Desktop UIGoWakuApplication servicesCamillaDSP domain modelConfiguration managerYAML parsing andpreservationCamillaDSP WebSocket clientLocal filesYAML and FIR assetsCamillaDSP engineWebSocket JSON

The UI should not communicate directly with CamillaDSP. All engine operations should pass through application services so that safety checks, validation, state management and error handling are applied consistently.

### **6.2 Main application modules**

| Module                | Responsibility                                         |
| --------------------- | ------------------------------------------------------ |
| Desktop UI            | Screens, controls, graphs and notifications            |
| Application services  | Coordinates operations and maintains application state |
| CamillaDSP client     | WebSocket connection and command handling              |
| Configuration manager | YAML parsing, editing, validation and saving           |
| Domain model          | Filters, pipeline, filter groups and assignments       |
| Filter analysis       | Frequency response and filter calculations             |
| Asset manager         | FIR files and other external dependencies              |
| State manager         | Saved, working and runtime state reconciliation        |
| Diagnostics           | Logs, errors, connection and validation reporting      |

### **6.3 CamillaDSP communication**

Use CamillaDSP's native WebSocket API.

The client should initially implement the relevant operations:

| Operation              | Purpose                                       |
| ---------------------- | --------------------------------------------- |
| GetVersion             | Identify engine version                       |
| GetConfig              | Retrieve active configuration                 |
| GetConfigFilePath      | Identify active configuration file            |
| GetState               | Read engine state                             |
| GetCaptureSignalRange  | Monitor input levels                          |
| GetPlaybackSignalRange | Monitor output levels                         |
| GetCaptureRate         | Monitor capture rate                          |
| GetBufferLevel         | Inspect buffer status                         |
| GetClippedSamples      | Monitor clipping                              |
| ReadConfig             | Check configuration syntax                    |
| ValidateConfig         | Validate a configuration                      |
| PatchConfig            | Apply targeted changes                        |
| SetConfig              | Apply a complete configuration when necessary |

The precise availability and response structures of commands should be verified against the supported CamillaDSP versions. The current WebSocket documentation is the implementation reference: [CamillaDSP WebSocket API](https://www.camilladsp.com/docs/camilladsp/4.1.x/websocket/?utm_source=chatgpt.com).

The application should support automatic reconnection and re-synchronisation after a connection loss.

### **6.4 Connection model**

The initial version should support:

- Local CamillaDSP instance.
- User-specified hostname or IP address.
- User-specified WebSocket port.
- Connection testing.
- Automatic reconnection.
- Explicit connection status.

Remote operation can be supported without changing the core architecture, but local operation should be the primary tested scenario.

The application must not silently expose a CamillaDSP WebSocket endpoint to a wider network. Remote connections should require explicit configuration, and the UI should warn about unsecured network exposure.

### **6.5 Domain model**

The internal model should distinguish between native CamillaDSP entities and application-level abstractions.

An illustrative Go model:

```go
type DSPConfiguration struct {
    Version     string
    SourcePath  string
    OriginalYAML []byte
    Pipeline    []PipelineStep
    Filters     map[string]FilterDefinition
    Mixers      map[string]MixerDefinition
    Processors  map[string]ProcessorDefinition
}

type PipelineStep struct {
    ID          string
    Kind        string
    Name        string
    Channels    []int
    Bypassed    bool
    Description string
    Position    int
}

type FilterDefinition struct {
    Name       string
    Type       string
    Parameters map[string]any
    Raw        map[string]any
}

type FilterGroup struct {
    ID          string
    Name        string
    Description string
    Assignments []FilterAssignment
}

type FilterAssignment struct {
    FilterName string
    StepID     string
    Channel    int
    Position   int
}

type RuntimeState struct {
    Connected       bool
    EngineVersion   string
    ActiveConfig    string
    CorrectionBypass bool
}
```

This is a conceptual starting point, not a final schema. In particular:

- `PipelineStep` must preserve the complete native step definition.
- `FilterDefinition` must support type-specific parameters without discarding unknown fields.
- `FilterGroup` is an application abstraction, not a CamillaDSP YAML construct.
- Runtime state must be tracked separately from the saved configuration.

I would avoid making `map[string]any` the only representation of filter parameters. Use typed structures for supported filter types, with a raw representation retained for round-tripping and forward compatibility.

### **6.6 Frequency response calculation**

The filter response engine should be independent of the UI.

It should accept a collection of native filter definitions and calculate their combined response.

For the initial version:

- Implement accurate biquad response calculations.
- Support combinations of biquads.
- Support gain and delay.
- Support FIR response analysis from coefficient files.
- Calculate combined magnitude and phase.
- Allow selectable frequency ranges and graph scales.

The graph should use a logarithmic frequency axis, with a useful default range of 10 Hz to 24 kHz, adjusted to the applicable sample rate.

The response engine should be unit-tested against known filter responses and reference calculations.

### **6.7 GoWaku and UI strategy**

GoWaku should be treated as the proposed UI technology, but its suitability for this particular application should be demonstrated early.

The first technical prototype should prove:

- Native desktop window behaviour.
- Reliable application lifecycle.
- Responsive layouts.
- Fast interactive graph rendering.
- Smooth updates of connection and signal status.
- Keyboard shortcut handling.
- Packaging and distribution on the target Linux desktop.

The frequency-response graph is the most important UI risk to test. It should remain smooth when parameters are changed repeatedly.

If GoWaku proves unsuitable for interactive graphing or native desktop integration, the application architecture should allow the UI layer to be replaced without rewriting the CamillaDSP client or domain model.

## **7. Runtime state and reliability**

### **7.1 State reconciliation**

The application must never assume that the configuration it last sent is still the configuration running in CamillaDSP.

It should periodically or event-driven:

- Read the current engine state.
- Detect configuration changes.
- Detect unexpected bypass-state changes.
- Reconcile its internal runtime model.
- Warn about external modifications.

The UI should distinguish between:

- Desired state.
- Applied state.
- State reported by CamillaDSP.

### **7.2 Error handling**

The application should handle:

- CamillaDSP not running.
- WebSocket connection failure.
- Unsupported engine version.
- Invalid YAML.
- Invalid filter definitions.
- Missing FIR files.
- Configuration validation failure.
- Patch application failure.
- Unexpected runtime configuration changes.
- Engine restart during an operation.

A failed operation must not leave the UI showing a successful state.

### **7.3 Safe operation**

The application should never silently:

- Change audio device selection.
- Change channel mappings.
- Change master gain.
- Change crossover settings.
- Disable speaker protection.
- Replace a working configuration without validation.
- Overwrite an original configuration without a backup.

A configuration change that could affect output levels should require explicit confirmation.

## **8. Security and privacy**

For the initial local desktop application:

- Store configuration locally.
- Do not require a cloud account.
- Do not upload audio or filter files.
- Do not introduce telemetry by default.
- Keep remote WebSocket access opt-in.
- Warn when using an unencrypted remote connection.
- Avoid storing credentials in plaintext if authentication is added later.

The application should be usable entirely offline once installed.

## **9. Development phases**

I would build this incrementally, proving the CamillaDSP integration before investing heavily in the interface.

1. **Phase 1 — Connection and configuration inspection**
   - Connect to a running CamillaDSP instance.
   - Retrieve engine version and active configuration.
   - Import a YAML file.
   - Parse pipeline structure and filter definitions.
   - Resolve FIR coefficient references.
   - Display the pipeline in execution order.

   **Deliverable:** A working desktop application that can inspect an existing CamillaDSP installation without modifying it.
2. **Phase 2 — Filter library and visualisation**
   - Implement native filter models.
   - Display filter definitions and assignments.
   - Build the filter editor.
   - Implement biquad response calculations.
   - Display combined channel responses.
   - Add FIR metadata and response inspection.

   **Deliverable:** A usable filter-management and inspection application.
3. **Phase 3 — Safe global bypass**
   - Allow the user to designate a correction group.
   - Analyse bypass eligibility.
   - Implement targeted WebSocket patches.
   - Preserve and restore original bypass states.
   - Verify the result against the live configuration.
   - Test switching while audio is playing.

   **Deliverable:** Reliable correction on/off switching without changing the audio player or disturbing unrelated processing.
4. **Phase 4 — Editing and configuration management**
   - Edit native filter parameters.
   - Save working configurations.
   - Validate before applying.
   - Back up existing configurations.
   - Detect external changes.
   - Support reverting and restoring previous versions.

   **Deliverable:** A complete native CamillaDSP configuration editor for supported filter types.
5. **Phase 5 — Alternative filter sets and A/B**
   - Create and manage alternative correction groups.
   - Compare compatible groups.
   - Switch between A and B.
   - Show the currently active group.
   - Measure switching behaviour and any audible interruption.
   - Add optional level matching if a reliable approach is established.

   **Deliverable:** A practical listening-oriented filter comparison tool.
6. **Phase 6 — Advanced features**
   - More filter types and processors.
   - Advanced pipeline editing.
   - Improved FIR analysis.
   - Remote CamillaDSP connections.
   - Configuration history and comparison.
   - Additional diagnostics and monitoring.

## **10. MVP acceptance criteria**

The first useful release should be considered complete when all of the following work:

- Connect to a running local CamillaDSP instance.
- Read and display the active configuration.
- Import an existing YAML configuration without losing unsupported fields.
- Display the pipeline in its actual execution order.
- Identify filters that are actually used by the pipeline.
- Identify and display PEQ filter parameters.
- Display individual and combined PEQ frequency responses.
- Let the user designate a correction filter group.
- Determine whether that group can be safely bypassed.
- Toggle correction bypass while audio is playing.
- Preserve crossover, routing, delays, protection and other unrelated processing.
- Restore the previous filter state when bypass is disabled.
- Verify runtime state with CamillaDSP after every change.
- Recover gracefully from a WebSocket disconnection.
- Never report a successful change before CamillaDSP confirms it.

## **11. Explicitly out of scope for the initial product**

To keep the first version focused, I would exclude:

- Audio playback and transport controls.
- Music library management.
- Room measurement and acoustic analysis.
- Automatic filter generation.
- Loudspeaker design.
- REW, Acourate and Equalizer APO import.
- Arbitrary audio routing and device management beyond configuration inspection.
- Cloud services and user accounts.
- Building a replacement DSP engine.

External filter-format import can be added later without changing the native-first foundation.

## **12. Key technical decisions to settle before implementation**

There are a few points worth proving in a small prototype rather than making assumptions.

| Question              | Proposed decision                                                              |
| --------------------- | ------------------------------------------------------------------------------ |
| Live bypass           | Patch pipeline-step `bypassed` properties                                      |
| Configuration editing | Preserve native YAML and make targeted changes                                 |
| Runtime communication | Native CamillaDSP WebSocket API                                                |
| Filter grouping       | Application-level metadata mapped to pipeline steps                            |
| Filter calculations   | Independent Go library                                                         |
| FIR handling          | Inspect referenced coefficient files without moving them                       |
| A/B switching         | First use safe filter-step bypass; later support compatible alternative groups |
| UI                    | GoWaku, subject to a graph-rendering prototype                                 |

One particularly important implementation detail: **the application needs a persistent way to remember which pipeline steps belong to a correction group.** I would store that as application metadata in a separate sidecar file, rather than inserting proprietary fields into CamillaDSP's YAML.

That keeps the native configuration portable and avoids making it dependent on this application.

## **13. Recommended first engineering milestone**

I would not start by building the entire interface. I'd build a small vertical slice that proves the most important technical assumption:

**Proof of concept: live correction bypass**

1. Connect to CamillaDSP over WebSocket.
2. Read its active YAML configuration.
3. Identify a designated PEQ correction group.
4. Apply a targeted bypass patch.
5. Read back the configuration and verify the change.
6. Restore the original state.
7. Repeat while an external player is streaming audio.

First milestone

**Success condition:** The audio continues playing, correction can be switched on and off reliably, and no unrelated pipeline settings change.

This validates the most important product feature before we commit to the rest of the architecture.

**Reference documentation**

- [CamillaDSP WebSocket API](https://www.camilladsp.com/docs/camilladsp/4.1.x/websocket/?utm_source=chatgpt.com)
- [CamillaDSP pipeline and bypass behaviour](https://www.camilladsp.com/docs/camilladsp/4.0.x/?utm_source=chatgpt.com)
- [CamillaDSP architecture and components](https://www.camilladsp.com/docs/?utm_source=chatgpt.com)

The next useful step would be to turn this into a technical implementation specification: exact Go packages, data structures, WebSocket message handling, YAML preservation strategy, bypass algorithm and test cases.
