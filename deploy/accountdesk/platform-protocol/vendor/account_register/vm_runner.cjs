#!/usr/bin/env node
// Minimal Sentinel SDK VM runner.
//
// Input JSON on stdin:
// {
//   "mode": "enforcement_t" | "so",
//   "sentinel_resp": {...},
//   "key": "gAAAAAC...~S",
//   "oai_did": "...",
//   "sdk_url": "https://sentinel.openai.com/backend-api/sentinel/sdk.js",
//   "so_state": {...},
//   "environment_snapshot": {...},  // optional output from capture_sentinel_live.py
//   "vm_timeout_ms": 800,
//   "sdk_path": "D:/.../chatgpt/sentinel_sdk.js"
// }

const fs = require("fs");
const path = require("path");
const nodeCrypto = require("crypto");
const vm = require("vm");

const DEFAULT_SDK_URL = "https://sentinel.openai.com/backend-api/sentinel/sdk.js";
const ORIGINAL_FUNCTION_TO_STRING = Function.prototype.toString;
const NATIVE_LIKE_SOURCES = new WeakMap();
const LENIENT_FUNCTION_ORIGINS = new WeakMap();
let nativeLikeToStringInstalled = false;
const WINDOW_KEY_SKIP = new Set([
  "window",
  "self",
  "global",
  "globalThis",
  "top",
  "parent",
  "location",
  "document",
  "navigator",
  "screen",
  "performance",
  "crypto",
  "localStorage",
  "sessionStorage",
  "SentinelSDK",
]);

function readStdin() {
  return new Promise((resolve) => {
    let data = "";
    process.stdin.setEncoding("utf8");
    process.stdin.on("data", (chunk) => (data += chunk));
    process.stdin.on("end", () => resolve(data));
  });
}

function fetchText(url) {
  return new Promise((resolve, reject) => {
    const client = url.startsWith("https:") ? require("https") : require("http");
    client
      .get(url, (res) => {
        if (res.statusCode >= 300 && res.statusCode < 400 && res.headers.location) {
          fetchText(new URL(res.headers.location, url).toString()).then(resolve, reject);
          return;
        }
        if (res.statusCode !== 200) {
          reject(new Error(`SDK fetch failed: ${res.statusCode} ${url}`));
          res.resume();
          return;
        }
        let data = "";
        res.setEncoding("utf8");
        res.on("data", (chunk) => {
          data += chunk;
        });
        res.on("end", () => resolve(data));
      })
      .on("error", reject);
  });
}

async function readSdkSource(input) {
  const sdkPath =
    input.sdk_path ||
    path.resolve(__dirname, "..", "chatgpt", "sentinel_sdk.js");
  if (sdkPath && fs.existsSync(sdkPath)) {
    return fs.readFileSync(sdkPath, "utf8");
  }
  return fetchText(input.sdk_url || DEFAULT_SDK_URL);
}

function defineGlobal(name, value) {
  try {
    Object.defineProperty(globalThis, name, {
      value,
      configurable: true,
      enumerable: true,
      writable: true,
    });
  } catch {
    globalThis[name] = value;
  }
}

function defineHiddenGlobal(name, value) {
  try {
    Object.defineProperty(globalThis, name, {
      value,
      configurable: true,
      enumerable: false,
      writable: true,
    });
  } catch {
    globalThis[name] = value;
  }
}

function lenientFunctionGetMode() {
  const mode = String(globalThis.__openReverseLabLenientFunctionGetMode || "bind");
  if (mode === "unbound" || mode === "undefined") return mode;
  return "bind";
}

function propSafeSummary(prop) {
  const type = typeof prop;
  let text = "";
  try {
    text = type === "symbol" ? String(prop) : String(prop);
  } catch {
    text = "";
  }
  return {
    prop_type: type,
    prop_string_length: text.length,
    prop_sha256_prefix: sha256PrefixString(text),
  };
}

function lenientFunctionStats() {
  if (!globalThis.__openReverseLabLenientFunctionStats) {
    defineHiddenGlobal("__openReverseLabLenientFunctionStats", {
      mode: lenientFunctionGetMode(),
      returned_function_count: 0,
      returned_undefined_count: 0,
      family_histogram: {},
      mode_histogram: {},
      role_histogram: {},
    });
  }
  return globalThis.__openReverseLabLenientFunctionStats;
}

function markLenientFunctionOrigin(value, origin) {
  try {
    if (typeof value === "function") LENIENT_FUNCTION_ORIGINS.set(value, origin);
  } catch {}
  return value;
}

function lenientOriginFor(value) {
  try {
    if (typeof value !== "function") return null;
    const origin = LENIENT_FUNCTION_ORIGINS.get(value);
    return origin && typeof origin === "object" ? { ...origin } : null;
  } catch {
    return null;
  }
}

function recordLenientFunctionReturn(family, role, mode, prop, returnedUndefined = false) {
  try {
    const stats = lenientFunctionStats();
    stats.mode = lenientFunctionGetMode();
    if (returnedUndefined) stats.returned_undefined_count++;
    else stats.returned_function_count++;
    incrementCount(stats.family_histogram, family);
    incrementCount(stats.mode_histogram, mode);
    incrementCount(stats.role_histogram, role);
  } catch {}
  return {
    family,
    role,
    mode,
    ...propSafeSummary(prop),
  };
}

function makeLenientSpecialFunction(family, role, prop, fn) {
  const mode = lenientFunctionGetMode();
  const origin = recordLenientFunctionReturn(family, role, mode, prop, false);
  return markLenientFunctionOrigin(fn, origin);
}

function lenientFamilyName(obj, family, fallback) {
  if (typeof family === "string" && family) return family;
  try {
    const tag = obj && obj[Symbol.toStringTag];
    if (typeof tag === "string" && tag) return tag;
  } catch {}
  return fallback;
}

function resolveLenientFunctionGet(value, target, prop, family) {
  if (NATIVE_LIKE_SOURCES.has(value)) return value;
  const mode = lenientFunctionGetMode();
  if (mode === "undefined") {
    recordLenientFunctionReturn(family, "target-function", mode, prop, true);
    return undefined;
  }
  if (mode === "unbound") {
    const origin = recordLenientFunctionReturn(family, "target-function", mode, prop, false);
    return markLenientFunctionOrigin(value, origin);
  }
  const bound = value.bind(target);
  const origin = recordLenientFunctionReturn(family, "target-function", mode, prop, false);
  return markLenientFunctionOrigin(bound, origin);
}

function makeLenientFn(fn = function () {}, family = "makeLenientFn") {
  let proxy;
  const familyName = lenientFamilyName(fn, family, "makeLenientFn");
  const handler = {
    get(target, prop) {
      if (prop === "then") return undefined;
      if (prop === Symbol.toPrimitive) return makeLenientSpecialFunction(familyName, "symbol-to-primitive", prop, () => "");
      if (prop === "toString") return makeLenientSpecialFunction(familyName, "toString", prop, () => "function () { [native code] }");
      if (prop === "valueOf") return makeLenientSpecialFunction(familyName, "valueOf", prop, () => 0);
      if (prop === "bind") return makeLenientSpecialFunction(familyName, "bind", prop, () => proxy);
      if (prop in target) {
        const value = target[prop];
        if (typeof value !== "function") return value;
        return resolveLenientFunctionGet(value, target, prop, familyName);
      }
      const mode = lenientFunctionGetMode();
      if (mode === "undefined") {
        recordLenientFunctionReturn(familyName, "missing-proxy", mode, prop, true);
        return undefined;
      }
      const origin = recordLenientFunctionReturn(familyName, "missing-proxy", mode, prop, false);
      return markLenientFunctionOrigin(proxy, origin);
    },
    apply(target, thisArg, args) {
      try {
        const value = Reflect.apply(target, thisArg, args);
        return value === undefined || value === null ? proxy : value;
      } catch {
        return proxy;
      }
    },
    construct() {
      return proxy;
    },
    has() {
      return true;
    },
    set(target, prop, value) {
      target[prop] = value;
      return true;
    },
  };
  proxy = new Proxy(fn, handler);
  markLenientFunctionOrigin(proxy, {
    family: familyName,
    role: "proxy",
    mode: "proxy",
    prop_type: "none",
    prop_string_length: 0,
    prop_sha256_prefix: sha256PrefixString(""),
  });
  return proxy;
}

function makeLenient(obj = {}, family = null) {
  let proxy;
  const familyName = lenientFamilyName(obj, family, "makeLenient");
  const fallback = makeLenientFn(() => proxy, `${familyName}.fallback`);
  const handler = {
    get(target, prop) {
      if (prop === "then") return undefined;
      if (prop === Symbol.toPrimitive) return makeLenientSpecialFunction(familyName, "symbol-to-primitive", prop, () => "");
      if (prop === "toString") return makeLenientSpecialFunction(familyName, "toString", prop, () => "[object Object]");
      if (prop === "valueOf") return makeLenientSpecialFunction(familyName, "valueOf", prop, () => 0);
      // Window property access trace during _n VM execution
      if (globalThis.__openReverseLabWindowPropertyAccessTraceEnabled && familyName.startsWith("window-key-hint:")) {
        try {
          const accessTrace = globalThis.__openReverseLabTurnstileVmExecutionTrace &&
            globalThis.__openReverseLabTurnstileVmExecutionTrace.window_property_access_trace;
          if (Array.isArray(accessTrace) && accessTrace.length < 2000) {
            const propString = typeof prop === "string" ? prop : String(prop);
            const existsInTarget = prop in target;
            accessTrace.push({
              family: familyName,
              prop_type: typeof prop,
              prop_string_length: propString.length,
              prop_sha256_prefix: sha256PrefixString(propString),
              exists_in_target: existsInTarget,
              at_set_count: globalThis.__openReverseLabTurnstileVmExecutionTrace
                ? globalThis.__openReverseLabTurnstileVmExecutionTrace.map_set_count
                : null,
            });
          }
        } catch {}
      }
      if (prop in target) {
        const value = target[prop];
        if (typeof value !== "function") return value;
        return resolveLenientFunctionGet(value, target, prop, familyName);
      }
      const mode = lenientFunctionGetMode();
      if (mode === "undefined") {
        recordLenientFunctionReturn(familyName, "missing-fallback", mode, prop, true);
        return undefined;
      }
      const origin = recordLenientFunctionReturn(familyName, "missing-fallback", mode, prop, false);
      return markLenientFunctionOrigin(fallback, origin);
    },
    has() {
      return true;
    },
    set(target, prop, value) {
      target[prop] = value;
      return true;
    },
  };
  proxy = new Proxy(obj, handler);
  return proxy;
}

function withToStringTag(obj, tag) {
  try {
    Object.defineProperty(obj, Symbol.toStringTag, {
      value: tag,
      configurable: true,
    });
  } catch {}
  return obj;
}

function defineGetter(target, key, getter, enumerable = true) {
  const nativeGetter =
    typeof getter === "function" && typeof key === "string" ? nativeLike(`get ${key}`, getter) : getter;
  try {
    Object.defineProperty(target, key, {
      get: nativeGetter,
      configurable: true,
      enumerable,
    });
  } catch {}
}

function defineValue(target, key, value, enumerable = false, writable = true) {
  try {
    Object.defineProperty(target, key, {
      value,
      configurable: true,
      enumerable,
      writable,
    });
  } catch {
    target[key] = value;
  }
}

function nativeSource(name) {
  return `function ${name}() { [native code] }`;
}

const nativeLikeToStringShim = {
  toString() {
    const source = NATIVE_LIKE_SOURCES.get(this);
    if (source) return source;
    return ORIGINAL_FUNCTION_TO_STRING.call(this);
  },
}.toString;

function installNativeLikeToStringShim() {
  if (nativeLikeToStringInstalled) return;
  nativeLikeToStringInstalled = true;
  NATIVE_LIKE_SOURCES.set(nativeLikeToStringShim, nativeSource("toString"));
  try {
    Object.defineProperty(Function.prototype, "toString", {
      value: nativeLikeToStringShim,
      configurable: true,
      writable: true,
    });
  } catch {}
}

function nativeLike(name, fn = function () {}, sourceOverride = null) {
  installNativeLikeToStringShim();
  const source = typeof sourceOverride === "string" ? sourceOverride : nativeSource(name);
  try {
    NATIVE_LIKE_SOURCES.set(fn, source);
  } catch {}
  try {
    Object.defineProperty(fn, "name", { value: name, configurable: true });
  } catch {}
  try {
    Object.defineProperty(fn, "toString", {
      value: () => source,
      configurable: true,
    });
  } catch {}
  return fn;
}

function syntheticWrapperSource(label, targetLength) {
  const prefix = `function() {\n/* open-reverselab capture wrapper: ${label} `;
  const suffix = ` */\n}`;
  const fillerLength = Math.max(0, targetLength - prefix.length - suffix.length);
  return `${prefix}${"x".repeat(fillerLength)}${suffix}`;
}

function applyKeyHints(target, keys) {
  const stats = {
    input_key_count: Array.isArray(keys) ? keys.length : 0,
    applied_key_count: 0,
    skipped_existing_count: 0,
    skipped_skiplist_count: 0,
    invalid_key_count: 0,
    error_count: 0,
  };
  if (!Array.isArray(keys)) return stats;
  for (const key of keys) {
    if (typeof key !== "string" || !key) {
      stats.invalid_key_count++;
      continue;
    }
    if (Object.prototype.hasOwnProperty.call(target, key)) {
      stats.skipped_existing_count++;
      continue;
    }
    try {
      target[key] = makeLenient({});
      stats.applied_key_count++;
    } catch {
      stats.error_count++;
    }
  }
  return stats;
}

function sha256PrefixString(value) {
  return nodeCrypto.createHash("sha256").update(String(value), "utf8").digest("hex").slice(0, 16);
}

function sha256PrefixBytes(view) {
  if (!view || typeof view.byteLength !== "number") return null;
  const bytes = Buffer.from(view.buffer, view.byteOffset || 0, view.byteLength);
  return nodeCrypto.createHash("sha256").update(bytes).digest("hex").slice(0, 16);
}

function setupRandomProbe() {
  const trace = [];
  const traceHead = [];
  const stats = {
    math_random: 0,
    crypto_getRandomValues: 0,
    crypto_randomUUID: 0,
    trace_index: 0,
  };
  defineGlobal("__openReverseLabRandomTrace", trace);
  defineGlobal("__openReverseLabRandomTraceHead", traceHead);
  defineGlobal("__openReverseLabRandomStats", stats);
  defineGlobal("__openReverseLabSdkPhaseRandomTrace", []);
  defineGlobal("__openReverseLabSdkPublicTokenCalls", []);
  defineHiddenGlobal("__openReverseLabSdkConfigProbes", []);
  defineGlobal("__openReverseLabRecordRandomTrace", (entry) => {
    const item = {
      ...entry,
      index: stats.trace_index++,
      at_ms: typeof performance !== "undefined" && performance.now
        ? Math.round(performance.now() * 1000) / 1000
        : null,
    };
    if (traceHead.length < 40) traceHead.push(item);
    trace.push(item);
    if (trace.length > 120) trace.splice(0, trace.length - 120);
    return item;
  });
  return { trace, stats };
}

function stringList(value) {
  return Array.isArray(value) ? value.filter((item) => typeof item === "string") : [];
}

function installObjectKeysOverride(overrides) {
  if (!overrides || typeof overrides !== "object") return;
  const windowKeys = stringList(overrides.window);
  const documentKeys = stringList(overrides.document);
  const navigatorProtoKeys = stringList(overrides.navigator_proto);
  if (!windowKeys.length && !documentKeys.length && !navigatorProtoKeys.length) return;
  const originalObjectKeys = Object.keys;
  const navigatorProto = typeof navigator !== "undefined" ? Object.getPrototypeOf(navigator) : null;
  const objectKeys = nativeLike("keys", function keys(value) {
    if (value === globalThis || value === window) {
      return windowKeys.length ? windowKeys.slice() : originalObjectKeys(value);
    }
    if (typeof document !== "undefined" && value === document) {
      return documentKeys.length ? documentKeys.slice() : originalObjectKeys(value);
    }
    if (navigatorProto && value === navigatorProto) {
      return navigatorProtoKeys.length ? navigatorProtoKeys.slice() : originalObjectKeys(value);
    }
    return originalObjectKeys(value);
  });
  try {
    Object.defineProperty(Object, "keys", {
      value: objectKeys,
      configurable: true,
      writable: true,
    });
  } catch {
    Object.keys = objectKeys;
  }
}

function summarizeSdkValue(value) {
  const type = typeof value;
  const out = { type };
  if (type === "string") {
    out.length = value.length;
    out.sha256_prefix = sha256PrefixString(value);
  } else if (value && type === "object") {
    try {
      out.keys = Object.keys(value).slice(0, 80);
      out.json_length = JSON.stringify(value).length;
    } catch (error) {
      out.error = String(error);
    }
  } else if (value != null) {
    out.value_length = String(value).length;
  }
  return out;
}

function summarizeAnswerValue(value) {
  const type = value === null ? "null" : typeof value;
  const out = { type };
  try {
    if (type === "string") {
      out.length = value.length;
      out.sha256_prefix = sha256PrefixString(value);
    } else if (type === "number") {
      out.zero = value === 0;
      out.integer = Number.isInteger(value);
      out.string_length = String(value).length;
    } else if (type === "boolean") {
      out.truthy = Boolean(value);
    } else if (type === "function") {
      const source = Function.prototype.toString.call(value);
      out.source_len = source.length;
      out.native = source.includes("[native code]");
    } else if (value && type === "object") {
      out.constructor_name = value.constructor && value.constructor.name ? value.constructor.name : null;
      out.tag = Object.prototype.toString.call(value);
      if (typeof value.length === "number") out.length = value.length;
      if (typeof value.size === "number") out.size = value.size;
      try {
        const keys = Object.keys(value);
        out.own_keys = {
          count: keys.length,
          sha256_prefix: sha256PrefixString(JSON.stringify(keys.sort())),
        };
      } catch (error) {
        out.own_keys = { error: String(error) };
      }
      try {
        const json = JSON.stringify(value);
        out.json_length = typeof json === "string" ? json.length : null;
      } catch (error) {
        out.json_error = String(error);
      }
    } else if (value !== undefined) {
      out.string_length = String(value).length;
    }
  } catch (error) {
    out.error = String(error);
  }
  return out;
}

function summarizeAnswers(answers) {
  const out = {
    present: !!answers,
    type: answers === null ? "null" : typeof answers,
    constructor_name: answers && answers.constructor && answers.constructor.name ? answers.constructor.name : null,
    size: answers && typeof answers.size === "number" ? answers.size : null,
    entry_count: 0,
    key_type_counts: {},
    value_type_counts: {},
    entries: [],
  };
  try {
    if (!answers || typeof answers.entries !== "function") return out;
    let index = 0;
    for (const [key, value] of answers.entries()) {
      const keyShape = summarizeAnswerValue(key);
      const valueShape = summarizeAnswerValue(value);
      out.key_type_counts[keyShape.type] = (out.key_type_counts[keyShape.type] || 0) + 1;
      out.value_type_counts[valueShape.type] = (out.value_type_counts[valueShape.type] || 0) + 1;
      if (out.entries.length < 20) {
        out.entries.push({ index, key: keyShape, value: valueShape });
      }
      index++;
      if (index >= 200) {
        out.truncated = true;
        break;
      }
    }
    out.entry_count = index;
  } catch (error) {
    out.error = String(error);
  }
  return out;
}

function compactKeyList(keys) {
  const list = Array.isArray(keys) ? keys.filter((key) => typeof key === "string") : [];
  return {
    count: list.length,
    sha256_prefix: sha256PrefixString(JSON.stringify(list)),
  };
}

function summarizeRuntimeConfigInputs() {
  const out = {};
  try {
    out.document_keys = compactKeyList(Object.keys(document));
  } catch (error) {
    out.document_keys = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    out.window_keys = compactKeyList(Object.keys(window));
  } catch (error) {
    out.window_keys = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    out.navigator_proto_keys = compactKeyList(Object.keys(Object.getPrototypeOf(navigator)));
  } catch (error) {
    out.navigator_proto_keys = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    const scripts = Array.from(document.scripts || []);
    out.document_scripts = {
      count: scripts.length,
      src_shapes: scripts.slice(0, 10).map((item) => summarizeAnswerValue(item && item.src)),
    };
  } catch (error) {
    out.document_scripts = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    out.navigator = {
      userAgent: summarizeAnswerValue(navigator.userAgent),
      language: summarizeAnswerValue(navigator.language),
      languages_count: Array.isArray(navigator.languages) ? navigator.languages.length : null,
      hardwareConcurrency: summarizeAnswerValue(navigator.hardwareConcurrency),
    };
  } catch (error) {
    out.navigator = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    out.performance_memory = {
      jsHeapSizeLimit: summarizeAnswerValue(performance && performance.memory && performance.memory.jsHeapSizeLimit),
    };
  } catch (error) {
    out.performance_memory = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    out.window_feature_flags = {
      ai: Number("ai" in window),
      createPRNG: Number("createPRNG" in window),
      cache: Number("cache" in window),
      data: Number("data" in window),
      solana: Number("solana" in window),
      dump: Number("dump" in window),
      InstallTrigger: Number("InstallTrigger" in window),
    };
  } catch (error) {
    out.window_feature_flags = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  try {
    out.location_search_keys = compactKeyList([...new URLSearchParams(window.location.search).keys()]);
  } catch (error) {
    out.location_search_keys = { error_type: error && error.name ? String(error.name) : "Error" };
  }
  return out;
}

function normalizeConfigProbeEntryIndices(value) {
  if (!Array.isArray(value)) return [];
  const out = [];
  const seen = new Set();
  for (const item of value) {
    const index = Math.floor(Number(item));
    if (!Number.isInteger(index) || index < 0 || seen.has(index)) continue;
    seen.add(index);
    out.push(index);
  }
  return out.slice(0, 40);
}

function normalizeConfigSourceReplayProbes(value) {
  if (!Array.isArray(value)) return [];
  return value
    .map((probe) => {
      if (!probe || typeof probe !== "object" || !Array.isArray(probe.picks)) return null;
      const resultEntries = [];
      if (Array.isArray(probe.result_entries_raw)) {
        for (const entry of probe.result_entries_raw) {
          if (!entry || typeof entry !== "object") continue;
          const index = Math.floor(Number(entry.index));
          if (!Number.isInteger(index) || index < 0) continue;
          const raw = Object.prototype.hasOwnProperty.call(entry, "value_raw")
            ? entry.value_raw
            : entry.value_string_raw;
          if (raw === null || ["string", "number", "boolean"].includes(typeof raw)) {
            resultEntries.push({ index, value_raw: raw });
          }
        }
      }
      const picks = [];
      for (const pick of probe.picks) {
        if (!pick || typeof pick !== "object") continue;
        const sourceLabel = typeof pick.source_label === "string" ? pick.source_label : "";
        if (!sourceLabel) continue;
        const item = { source_label: sourceLabel };
        if (typeof pick.selected_key_raw === "string") item.selected_key_raw = pick.selected_key_raw;
        if (typeof pick.selected_property_to_string_raw === "string") {
          item.selected_property_to_string_raw = pick.selected_property_to_string_raw;
        }
        picks.push(item);
      }
      return picks.length || resultEntries.length ? { picks, result_entries_raw: resultEntries } : null;
    })
    .filter(Boolean)
    .slice(0, 20);
}

function applyConfigSourceReplay(value, replayProbe) {
  if (!Array.isArray(value) || !replayProbe) {
    return { value, applied: [] };
  }
  const indexBySource = {
    document_script_src_random_entry: 5,
    navigator_proto_random_entry: 10,
    document_key_random_entry: 11,
    window_key_random_entry: 12,
  };
  const out = value.slice();
  const applied = [];
  const rawAppliedIndices = new Set();
  if (Array.isArray(replayProbe.result_entries_raw)) {
    for (const entry of replayProbe.result_entries_raw) {
      if (!entry || typeof entry !== "object") continue;
      const index = Math.floor(Number(entry.index));
      if (!Number.isInteger(index) || index < 0 || index >= out.length) continue;
      const replacement = entry.value_raw;
      if (!(replacement === null || ["string", "number", "boolean"].includes(typeof replacement))) continue;
      out[index] = replacement;
      rawAppliedIndices.add(index);
      applied.push({
        source_label: "result_entry_raw",
        index,
        value: summarizeAnswerValue(replacement),
      });
    }
  }
  if (!Array.isArray(replayProbe.picks)) return { value: out, applied };
  for (const pick of replayProbe.picks) {
    const index = indexBySource[pick.source_label];
    if (!Number.isInteger(index) || index < 0 || index >= out.length) continue;
    if (rawAppliedIndices.has(index)) continue;
    let replacement = null;
    if (
      pick.source_label === "navigator_proto_random_entry" &&
      typeof pick.selected_property_to_string_raw === "string"
    ) {
      replacement = pick.selected_property_to_string_raw;
    } else if (typeof pick.selected_key_raw === "string") {
      replacement = pick.selected_key_raw;
    }
    if (typeof replacement !== "string") continue;
    out[index] = replacement;
    applied.push({
      source_label: pick.source_label,
      index,
      value: summarizeAnswerValue(replacement),
    });
  }
  return { value: out, applied };
}

function configValuesFromRawEntries(rawEntries) {
  if (!Array.isArray(rawEntries)) return { values: [], count: 0 };
  const values = [];
  let count = 0;
  for (const entry of rawEntries) {
    if (!entry || typeof entry !== "object") continue;
    const index = Math.floor(Number(entry.index));
    if (!Number.isInteger(index) || index < 0) continue;
    const raw = Object.prototype.hasOwnProperty.call(entry, "value_raw")
      ? entry.value_raw
      : entry.value_string_raw;
    if (!(raw === null || ["string", "number", "boolean"].includes(typeof raw))) continue;
    values[index] = raw;
    count++;
  }
  return { values, count };
}

function safeConfigStringList(values) {
  if (!Array.isArray(values)) return [];
  return values.filter((value) => typeof value === "string");
}

function configPickSummary(sourceLabel, randomPosition, randomValues, candidates) {
  const values = safeConfigStringList(candidates);
  const randomValue = randomValues[randomPosition];
  const selectedIndex =
    Number.isFinite(randomValue) && values.length > 0
      ? Math.floor(randomValue * values.length)
      : null;
  const out = {
    source_label: sourceLabel,
    random_position: randomPosition,
    candidate_list: compactKeyList(values),
    selected_index: selectedIndex,
  };
  if (selectedIndex !== null && selectedIndex >= 0 && selectedIndex < values.length) {
    const selectedValue = values[selectedIndex];
    out.selected_value = summarizeAnswerValue(selectedValue);
    if (sourceLabel === "navigator_proto_random_entry") {
      try {
        const propertyValue = navigator[selectedValue];
        out.selected_property_value = summarizeAnswerValue(propertyValue);
        out.selected_property_to_string = summarizeAnswerValue(
          propertyValue && propertyValue.toString ? propertyValue.toString() : String(propertyValue)
        );
      } catch (error) {
        out.selected_property_error_type = error && error.name ? String(error.name) : "Error";
      }
    }
  }
  return out;
}

function summarizeConfigSourceSelections(randomValues) {
  const scripts = safeConfigStringList(
    Array.from((document && document.scripts) || [])
      .map((item) => item && item.src)
      .filter(Boolean)
  );
  return {
    random_call_count: randomValues.length,
    picks: [
      configPickSummary("document_script_src_random_entry", 1, randomValues, scripts),
      configPickSummary("navigator_proto_random_entry", 3, randomValues, Object.keys(Object.getPrototypeOf(navigator))),
      configPickSummary("document_key_random_entry", 4, randomValues, Object.keys(document)),
      configPickSummary("window_key_random_entry", 5, randomValues, Object.keys(window)),
    ],
  };
}

const CONFIG_ENTRY_SOURCE_LABELS = {
  0: "screen_size_sum",
  1: "date_string",
  2: "performance_memory_js_heap_size_limit",
  3: "math_random_direct_1",
  4: "navigator_user_agent",
  5: "document_script_src_random_entry",
  6: "document_script_data_build",
  7: "navigator_language",
  8: "navigator_languages_joined",
  9: "math_random_direct_2",
  10: "navigator_proto_random_entry",
  11: "document_key_random_entry",
  12: "window_key_random_entry",
  13: "performance_now",
  14: "sdk_sid",
  15: "location_search_keys_joined",
  16: "navigator_hardware_concurrency",
  17: "performance_time_origin",
  18: "window_feature_ai",
  19: "window_feature_createPRNG",
  20: "window_feature_cache",
  21: "window_feature_data",
  22: "window_feature_solana",
  23: "window_feature_dump",
  24: "window_feature_install_trigger",
};

function summarizeConfigResult(value, selectedIndices = []) {
  const out = {
    type: Array.isArray(value) ? "array" : value === null ? "null" : typeof value,
    length: Array.isArray(value) ? value.length : null,
    json_length: null,
    entries: [],
  };
  try {
    const json = JSON.stringify(value);
    out.json_length = typeof json === "string" ? json.length : null;
    if (typeof json === "string") out.sha256_prefix = sha256PrefixString(json);
  } catch (error) {
    out.json_error_type = error && error.name ? String(error.name) : "Error";
  }
  if (Array.isArray(value)) {
    const indices = selectedIndices.length
      ? selectedIndices.filter((index) => index >= 0 && index < value.length)
      : value.slice(0, 40).map((_, index) => index);
    if (selectedIndices.length) out.selected_indices = selectedIndices;
    out.entries = indices.map((index) => {
      const entry = {
        index,
        value: summarizeAnswerValue(value[index]),
      };
      if (CONFIG_ENTRY_SOURCE_LABELS[index]) {
        entry.source_label = CONFIG_ENTRY_SOURCE_LABELS[index];
      }
      return entry;
    });
  }
  return out;
}

function installConfigProbe(P, options = {}) {
  if (!P || typeof P.getConfig !== "function" || P.__openReverseLabConfigProbeInstalled) return;
  const originalGetConfig = P.getConfig;
  const selectedIndices = normalizeConfigProbeEntryIndices(options.entry_indices);
  const replayProbes = normalizeConfigSourceReplayProbes(options.replay_probes);
  let replayIndex = 0;
  try {
    Object.defineProperty(P, "__openReverseLabConfigProbeInstalled", {
      value: true,
      configurable: true,
    });
  } catch {}
  P.getConfig = function getConfigWithOpenReverseLabProbe(...args) {
    const beforeInputs = summarizeRuntimeConfigInputs();
    const randomValues = [];
    const originalRandomDescriptor = Object.getOwnPropertyDescriptor(Math, "random");
    const originalRandom = Math.random;
    let randomCaptureInstalled = false;
    try {
      try {
        Object.defineProperty(Math, "random", {
          configurable: true,
          writable: true,
          value: function openReverseLabConfigRandomCapture(...randomArgs) {
            const value = originalRandom.apply(this, randomArgs);
            if (randomValues.length < 20) randomValues.push(Number(value));
            return value;
          },
        });
        randomCaptureInstalled = true;
      } catch {}
      const originalValue = originalGetConfig.apply(this, args);
      const replay = applyConfigSourceReplay(originalValue, replayProbes[replayIndex++]);
      const value = replay.value;
      const item = {
        before_inputs: beforeInputs,
        result: summarizeConfigResult(value, selectedIndices),
        source_selections: summarizeConfigSourceSelections(randomValues),
      };
      if (replay.applied.length) item.replay_applied = replay.applied;
      const store = Array.isArray(globalThis.__openReverseLabSdkConfigProbes)
        ? globalThis.__openReverseLabSdkConfigProbes
        : [];
      store.push(item);
      if (store.length > 20) store.splice(0, store.length - 20);
      globalThis.__openReverseLabSdkConfigProbes = store;
      return value;
    } catch (error) {
      const store = Array.isArray(globalThis.__openReverseLabSdkConfigProbes)
        ? globalThis.__openReverseLabSdkConfigProbes
        : [];
      store.push({
        before_inputs: beforeInputs,
        error_type: error && error.name ? String(error.name) : "Error",
      });
      if (store.length > 20) store.splice(0, store.length - 20);
      globalThis.__openReverseLabSdkConfigProbes = store;
      throw error;
    } finally {
      if (randomCaptureInstalled) {
        try {
          if (originalRandomDescriptor) {
            Object.defineProperty(Math, "random", originalRandomDescriptor);
          } else {
            Math.random = originalRandom;
          }
        } catch {}
      }
    }
  };
}

function randomTraceCursor() {
  try {
    const stats = globalThis.__openReverseLabRandomStats || {};
    const trace = Array.isArray(globalThis.__openReverseLabRandomTrace)
      ? globalThis.__openReverseLabRandomTrace
      : [];
    return {
      trace_index: typeof stats.trace_index === "number" ? stats.trace_index : null,
      trace_length: trace.length,
    };
  } catch (error) {
    return { error: String(error) };
  }
}

function compactRandomTraceEntry(entry) {
  if (!entry || typeof entry !== "object") return { type: typeof entry };
  const out = {};
  for (const key of [
    "index",
    "source",
    "call",
    "result_type",
    "result_length",
    "result_string_length",
    "array_type",
    "length",
    "byte_length",
    "result_sha256_prefix",
    "bytes_sha256_prefix",
  ]) {
    if (key in entry) out[key] = entry[key];
  }
  return out;
}

function randomTraceWindowSummary(label, beforeCursor) {
  const afterCursor = randomTraceCursor();
  const trace = Array.isArray(globalThis.__openReverseLabRandomTrace)
    ? globalThis.__openReverseLabRandomTrace
    : [];
  const beforeIndex = beforeCursor && typeof beforeCursor.trace_index === "number"
    ? beforeCursor.trace_index
    : null;
  const afterIndex = typeof afterCursor.trace_index === "number" ? afterCursor.trace_index : null;
  const entries =
    beforeIndex === null || afterIndex === null
      ? []
      : trace.filter(
          (entry) =>
            entry &&
            typeof entry.index === "number" &&
            entry.index >= beforeIndex &&
            entry.index < afterIndex
        );
  const sourceCounts = {};
  for (const entry of entries) {
    const source = entry && typeof entry.source === "string" ? entry.source : "<unknown>";
    sourceCounts[source] = (sourceCounts[source] || 0) + 1;
  }
  const expectedCount = beforeIndex === null || afterIndex === null ? null : afterIndex - beforeIndex;
  return {
    label,
    before_trace_index: beforeIndex,
    after_trace_index: afterIndex,
    expected_entry_count: expectedCount,
    captured_entry_count: entries.length,
    truncated: expectedCount !== null && entries.length !== expectedCount,
    source_counts: sourceCounts,
    first_index: entries.length ? entries[0].index : null,
    last_index: entries.length ? entries[entries.length - 1].index : null,
    entries: entries.slice(-20).map(compactRandomTraceEntry),
  };
}

function performanceNowTraceCursor() {
  try {
    const stats = globalThis.__openReverseLabPerformanceNowStats || {};
    const trace = Array.isArray(globalThis.__openReverseLabPerformanceNowTrace)
      ? globalThis.__openReverseLabPerformanceNowTrace
      : [];
    return {
      trace_index: typeof stats.trace_index === "number" ? stats.trace_index : null,
      trace_length: trace.length,
    };
  } catch (error) {
    return { error: String(error) };
  }
}

function compactPerformanceNowTraceEntry(entry) {
  if (!entry || typeof entry !== "object") return { type: typeof entry };
  const out = {};
  for (const key of [
    "index",
    "call",
    "active_label",
    "value_source",
    "sequence_position",
    "fallback_position",
    "value_type",
    "value_string_length",
    "value_sha256_prefix",
  ]) {
    if (key in entry) out[key] = entry[key];
  }
  return out;
}

function firstNumericEntryField(entries, field) {
  const found = entries.find((entry) => entry && typeof entry[field] === "number");
  return found ? found[field] : null;
}

function lastNumericEntryField(entries, field) {
  for (let index = entries.length - 1; index >= 0; index--) {
    const entry = entries[index];
    if (entry && typeof entry[field] === "number") return entry[field];
  }
  return null;
}

function performanceNowTraceWindowSummary(label, beforeCursor) {
  const afterCursor = performanceNowTraceCursor();
  const trace = Array.isArray(globalThis.__openReverseLabPerformanceNowTrace)
    ? globalThis.__openReverseLabPerformanceNowTrace
    : [];
  const beforeIndex = beforeCursor && typeof beforeCursor.trace_index === "number"
    ? beforeCursor.trace_index
    : null;
  const afterIndex = typeof afterCursor.trace_index === "number" ? afterCursor.trace_index : null;
  const entries =
    beforeIndex === null || afterIndex === null
      ? []
      : trace.filter(
          (entry) =>
            entry &&
            typeof entry.index === "number" &&
            entry.index >= beforeIndex &&
            entry.index < afterIndex
        );
  const labelCounts = {};
  const sourceCounts = {};
  for (const entry of entries) {
    const labelName = entry && typeof entry.active_label === "string" ? entry.active_label : "<none>";
    const sourceName = entry && typeof entry.value_source === "string" ? entry.value_source : "<unknown>";
    labelCounts[labelName] = (labelCounts[labelName] || 0) + 1;
    sourceCounts[sourceName] = (sourceCounts[sourceName] || 0) + 1;
  }
  const expectedCount = beforeIndex === null || afterIndex === null ? null : afterIndex - beforeIndex;
  return {
    label,
    before_trace_index: beforeIndex,
    after_trace_index: afterIndex,
    expected_entry_count: expectedCount,
    captured_entry_count: entries.length,
    truncated: expectedCount !== null && entries.length !== expectedCount,
    active_label_counts: labelCounts,
    value_source_counts: sourceCounts,
    first_index: entries.length ? entries[0].index : null,
    last_index: entries.length ? entries[entries.length - 1].index : null,
    first_sequence_position: firstNumericEntryField(entries, "sequence_position"),
    last_sequence_position: lastNumericEntryField(entries, "sequence_position"),
    first_fallback_position: firstNumericEntryField(entries, "fallback_position"),
    last_fallback_position: lastNumericEntryField(entries, "fallback_position"),
    first_value_sha256_prefix: entries.length ? entries[0].value_sha256_prefix || null : null,
    last_value_sha256_prefix: entries.length ? entries[entries.length - 1].value_sha256_prefix || null : null,
    entries: entries.slice(-20).map(compactPerformanceNowTraceEntry),
  };
}

function answerLoopTraceCursor() {
  try {
    const trace = Array.isArray(globalThis.__openReverseLabAnswerLoopTrace)
      ? globalThis.__openReverseLabAnswerLoopTrace
      : [];
    return { trace_length: trace.length };
  } catch (error) {
    return { error: String(error) };
  }
}

function compactAnswerLoopTraceEntry(entry) {
  if (!entry || typeof entry !== "object") return { type: typeof entry };
  const out = {};
  for (const key of [
    "index",
    "active_label",
    "method",
    "attempt_index",
    "min_hit_attempt",
    "original_hit",
    "forced_miss",
    "result_type",
    "result_length",
    "result_sha256_prefix",
    "hit",
  ]) {
    if (key in entry) out[key] = entry[key];
  }
  if (entry.performance_now_trace && typeof entry.performance_now_trace === "object") {
    out.performance_now_trace = {
      captured_entry_count: entry.performance_now_trace.captured_entry_count,
      first_value_sha256_prefix: entry.performance_now_trace.first_value_sha256_prefix,
      last_value_sha256_prefix: entry.performance_now_trace.last_value_sha256_prefix,
      value_source_counts: entry.performance_now_trace.value_source_counts || {},
    };
  }
  return out;
}

function answerLoopTraceWindowSummary(label, beforeCursor) {
  const trace = Array.isArray(globalThis.__openReverseLabAnswerLoopTrace)
    ? globalThis.__openReverseLabAnswerLoopTrace
    : [];
  const beforeIndex = beforeCursor && typeof beforeCursor.trace_length === "number"
    ? beforeCursor.trace_length
    : null;
  const entries = beforeIndex === null ? [] : trace.slice(beforeIndex);
  const labelCounts = {};
  let hitCount = 0;
  let firstHit = null;
  for (const entry of entries) {
    const labelName = entry && typeof entry.active_label === "string" ? entry.active_label : "<none>";
    labelCounts[labelName] = (labelCounts[labelName] || 0) + 1;
    if (entry && entry.hit === true) {
      hitCount++;
      if (!firstHit) firstHit = compactAnswerLoopTraceEntry(entry);
    }
  }
  return {
    label,
    captured_entry_count: entries.length,
    active_label_counts: labelCounts,
    hit_count: hitCount,
    first_hit: firstHit,
    entries: entries.slice(-20).map(compactAnswerLoopTraceEntry),
  };
}

function primitiveShape(value) {
  const type = value === null ? "null" : typeof value;
  const out = { type };
  try {
    if (type === "number") {
      out.zero = value === 0;
      out.integer = Number.isInteger(value);
      out.string_length = String(value).length;
    } else if (type === "string") {
      out.length = value.length;
      out.sha256_prefix = sha256PrefixString(value);
    } else if (value !== undefined && value !== null) {
      out.truthy = Boolean(value);
      out.string_length = String(value).length;
    }
  } catch (error) {
    out.error = String(error);
  }
  return out;
}

function timeShape() {
  const out = {};
  try {
    out.date_now = primitiveShape(Date.now());
  } catch (error) {
    out.date_now = { type: "error", string_length: String(error).length };
  }
  try {
    out.performance_now = primitiveShape(performance.now());
  } catch (error) {
    out.performance_now = { type: "error", string_length: String(error).length };
  }
  try {
    out.performance_time_origin = primitiveShape(performance.timeOrigin);
  } catch (error) {
    out.performance_time_origin = { type: "error", string_length: String(error).length };
  }
  try {
    out.date_minus_performance = primitiveShape(Date.now() - performance.now());
  } catch (error) {
    out.date_minus_performance = { type: "error", string_length: String(error).length };
  }
  try {
    out.date_string = primitiveShape(String(new Date()));
  } catch (error) {
    out.date_string = { type: "error", string_length: String(error).length };
  }
  return out;
}

function recordPhaseRandomTrace(label, beforeCursor, extra = {}) {
  const summary = {
    ...randomTraceWindowSummary(label, beforeCursor),
    ...extra,
  };
  const store = Array.isArray(globalThis.__openReverseLabSdkPhaseRandomTrace)
    ? globalThis.__openReverseLabSdkPhaseRandomTrace
    : [];
  store.push(summary);
  if (store.length > 50) store.splice(0, store.length - 50);
  globalThis.__openReverseLabSdkPhaseRandomTrace = store;
  return summary;
}

function summarizeSdkState(P) {
  const state = {};
  try {
    state.P_type = typeof P;
    if (P && typeof P === "object") {
      state.P_keys = Object.keys(P).slice(0, 80);
      state.constructor_name = P.constructor && P.constructor.name ? P.constructor.name : null;
      state.sid = summarizeSdkValue(P.sid);
      state.requirementsSeed = summarizeSdkValue(P.requirementsSeed);
      state.errorPrefix = summarizeSdkValue(P.errorPrefix);
      state.maxAttempts = {
        type: typeof P.maxAttempts,
        value_length: P.maxAttempts == null ? null : String(P.maxAttempts).length,
      };
      state.cache_size = P.cache && typeof P.cache.size === "number" ? P.cache.size : null;
      state.answers_size = P.answers && typeof P.answers.size === "number" ? P.answers.size : null;
      state.answers_summary = summarizeAnswers(P.answers);
    }
  } catch (error) {
    state.error = String(error);
  }
  globalThis.__openReverseLabSdkStateSummary = state;
  return state;
}

function setupMock(input) {
  const now = Date.now();
  const env = input.environment_snapshot || input.browser_env || {};
  const nav = env.navigator || {};
  const screenInfo = env.screen || {};
  const locationInfo = env.location || {};
  const documentInfo = env.document || {};
  const perfInfo = env.performance || {};
  const storageInfo = env.storage || {};
  const windowInfo = env.window || {};
  const innerInfo = env.inner || {};
  const outerInfo = env.outer || {};
  const fixedTimeMs =
    typeof input.fixed_time_ms === "number"
      ? input.fixed_time_ms
      : Date.parse(env.captured_at || env.date_string || "") || now;
  const fixedPerformanceNow =
    typeof input.fixed_performance_now === "number"
      ? input.fixed_performance_now
      : typeof perfInfo.now === "number"
      ? perfInfo.now
      : 0;
  const performanceNowValues = Array.isArray(input.performance_now_values)
    ? input.performance_now_values
        .map((value) => Number(value))
        .filter((value) => Number.isFinite(value))
        .slice(0, 20000)
    : [];
  const performanceNowIncrementMs =
    typeof input.performance_now_increment_ms === "number" && Number.isFinite(input.performance_now_increment_ms)
      ? input.performance_now_increment_ms
      : 0;
  const performanceNowValuesActiveOnly = input.performance_now_values_active_only === true;
  let performanceNowIndex = 0;
  let performanceNowFallbackIndex = 0;
  const performanceNowTrace = [];
  const performanceNowStats = {
    trace_index: 0,
    sequence_length: performanceNowValues.length,
    increment_ms_configured: performanceNowIncrementMs !== 0,
    active_only: performanceNowValuesActiveOnly,
  };
  defineHiddenGlobal("__openReverseLabPerformanceNowTrace", performanceNowTrace);
  defineHiddenGlobal("__openReverseLabPerformanceNowStats", performanceNowStats);
  defineHiddenGlobal("__openReverseLabActivePerformanceLabel", null);
  defineHiddenGlobal("__openReverseLabAnswerLoopTrace", []);
  defineHiddenGlobal("__openReverseLabAnswerLoopStats", { trace_index: 0, wrapped: false });
  function nextPerformanceNow() {
    const activeLabel =
      typeof globalThis.__openReverseLabActivePerformanceLabel === "string"
        ? globalThis.__openReverseLabActivePerformanceLabel
        : null;
    const canUseSequence = !performanceNowValuesActiveOnly || activeLabel !== null;
    const hasSequenceValue = canUseSequence && performanceNowIndex < performanceNowValues.length;
    const value = hasSequenceValue
      ? performanceNowValues[performanceNowIndex]
      : fixedPerformanceNow + performanceNowFallbackIndex * performanceNowIncrementMs;
    const valueSource = hasSequenceValue
      ? "sequence"
      : performanceNowValuesActiveOnly && activeLabel === null
      ? "inactive-fixed"
      : performanceNowIncrementMs !== 0
      ? "increment"
      : "fixed";
    if (hasSequenceValue) performanceNowIndex++;
    else performanceNowFallbackIndex++;
    try {
      const entry = {
        index: performanceNowStats.trace_index++,
        call: performanceNowStats.trace_index,
        active_label: activeLabel,
        value_source: valueSource,
        ...(hasSequenceValue ? { sequence_position: performanceNowIndex - 1 } : {}),
        ...(!hasSequenceValue ? { fallback_position: performanceNowFallbackIndex - 1 } : {}),
        value_type: typeof value,
        value_string_length: String(value).length,
        value_sha256_prefix: sha256PrefixString(value),
      };
      performanceNowTrace.push(entry);
      if (performanceNowTrace.length > 20000) {
        performanceNowTrace.splice(0, performanceNowTrace.length - 20000);
      }
    } catch {}
    return value;
  }
  defineGlobal("__openReverseLabSkipPerformanceNowValues", (count) => {
    const parsed = Number(count);
    if (Number.isFinite(parsed) && parsed > 0) {
      performanceNowIndex = Math.min(
        performanceNowValues.length,
        performanceNowIndex + Math.floor(parsed)
      );
    }
    return performanceNowIndex;
  });
  const sdkUrl = input.sdk_url || DEFAULT_SDK_URL;
  const oaiDid = input.oai_did || ["00000000", "0000", "4000", "8000", "000000000000"].join("-");
  const randomProbe = setupRandomProbe();
  const firstRequirementsIdleRandomBurn = Math.max(
    0,
    Math.floor(Number(input.first_requirements_idle_random_burn || 0))
  );
  const requestIdleTimeRemainingMs = Number.isFinite(Number(input.request_idle_time_remaining_ms))
    ? Number(input.request_idle_time_remaining_ms)
    : 50;
  defineHiddenGlobal("__openReverseLabRequestIdleTimeRemainingMs", requestIdleTimeRemainingMs);
  const lenientFunctionGetModeInput = String(input.lenient_function_get_mode || "bind");
  const lenientFunctionGetModeValue =
    lenientFunctionGetModeInput === "unbound" || lenientFunctionGetModeInput === "undefined"
      ? lenientFunctionGetModeInput
      : "bind";
  defineHiddenGlobal("__openReverseLabLenientFunctionGetMode", lenientFunctionGetModeValue);
  defineHiddenGlobal("__openReverseLabLenientFunctionStats", {
    mode: lenientFunctionGetModeValue,
    returned_function_count: 0,
    returned_undefined_count: 0,
    family_histogram: {},
    mode_histogram: {},
    role_histogram: {},
  });
  const answerLoopMinHitAttempts = {};
  if (Number.isFinite(Number(input.requirements_answer_loop_min_hit_attempt))) {
    answerLoopMinHitAttempts.getRequirementsToken = Math.max(
      0,
      Math.floor(Number(input.requirements_answer_loop_min_hit_attempt))
    );
  }
  if (Number.isFinite(Number(input.enforcement_answer_loop_min_hit_attempt))) {
    answerLoopMinHitAttempts.getEnforcementToken = Math.max(
      0,
      Math.floor(Number(input.enforcement_answer_loop_min_hit_attempt))
    );
  }
  defineHiddenGlobal("__openReverseLabAnswerLoopMinHitAttempts", answerLoopMinHitAttempts);
  const answerLoopForcedElapsed = {};
  if (
    Number.isFinite(Number(input.requirements_answer_loop_force_elapsed_attempt)) &&
    Number.isFinite(Number(input.requirements_answer_loop_force_elapsed_ms))
  ) {
    answerLoopForcedElapsed.getRequirementsToken = {
      attempt: Math.max(0, Math.floor(Number(input.requirements_answer_loop_force_elapsed_attempt))),
      elapsed_ms: Number(input.requirements_answer_loop_force_elapsed_ms),
    };
  }
  if (
    Number.isFinite(Number(input.enforcement_answer_loop_force_elapsed_attempt)) &&
    Number.isFinite(Number(input.enforcement_answer_loop_force_elapsed_ms))
  ) {
    answerLoopForcedElapsed.getEnforcementToken = {
      attempt: Math.max(0, Math.floor(Number(input.enforcement_answer_loop_force_elapsed_attempt))),
      elapsed_ms: Number(input.enforcement_answer_loop_force_elapsed_ms),
    };
  }
  defineHiddenGlobal("__openReverseLabAnswerLoopForcedElapsed", answerLoopForcedElapsed);
  defineHiddenGlobal("__openReverseLabFirstRequirementsIdleReplay", {
    active: false,
    applied: false,
    burn_count: firstRequirementsIdleRandomBurn,
    burns_applied: 0,
  });
  defineGlobal("__openReverseLabSummarizeSdkState", summarizeSdkState);
  const mathRandomValue =
    typeof input.math_random_value === "number"
      ? input.math_random_value
      : Number(input.math_random_value || 0.123456789);
  const mathRandomValues = Array.isArray(input.math_random_values)
    ? input.math_random_values
        .map((value) => Number(value))
        .filter((value) => Number.isFinite(value))
    : [];
  let mathRandomIndex = 0;
  defineGlobal("__openReverseLabSkipMathRandomValues", (count) => {
    const parsed = Number(count);
    if (Number.isFinite(parsed) && parsed > 0) {
      mathRandomIndex += Math.floor(parsed);
    }
    return mathRandomIndex;
  });
  const randomUuidValue =
    typeof input.crypto_random_uuid === "string" && input.crypto_random_uuid
      ? input.crypto_random_uuid
      : oaiDid;
  const randomUuidValues = Array.isArray(input.crypto_random_uuids)
    ? input.crypto_random_uuids.filter((value) => typeof value === "string" && value)
    : [];
  let randomUuidIndex = 0;
  const emulateCaptureRandomWrappers = input.emulate_capture_random_wrappers === true;
  const getRandomValuesFixtures = Array.isArray(input.crypto_get_random_values)
    ? input.crypto_get_random_values
        .map((item) => {
          if (typeof item === "string") return Buffer.from(item, "base64");
          if (item && typeof item.base64 === "string") return Buffer.from(item.base64, "base64");
          if (Array.isArray(item)) return Buffer.from(item);
          return null;
        })
        .filter((item) => item && item.length >= 0)
    : [];
  let getRandomValuesIndex = 0;
  const userAgent =
    input.user_agent ||
    nav.userAgent ||
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36";

  withToStringTag(globalThis, "Window");
  defineGlobal("window", globalThis);
  defineGlobal("self", globalThis);
  defineGlobal("global", globalThis);
  defineGlobal("top", makeLenient({ postMessage() {}, addEventListener() {}, removeEventListener() {} }, "top"));
  defineGlobal("parent", globalThis.top);
  defineGlobal(
    "location",
    makeLenient({
      href: locationInfo.href || "https://auth.openai.com/about-you",
      origin: locationInfo.origin || "https://auth.openai.com",
      pathname: locationInfo.pathname || "/about-you",
      search: locationInfo.search || "",
    }, "Location")
  );
  defineGlobal(
    "screen",
    makeLenient(withToStringTag({
      width: screenInfo.width || 1920,
      height: screenInfo.height || 1080,
      availWidth: screenInfo.availWidth || screenInfo.width || 1920,
      availHeight: screenInfo.availHeight || screenInfo.height || 1040,
      colorDepth: screenInfo.colorDepth || 24,
      pixelDepth: screenInfo.pixelDepth || 24,
    }, "Screen"))
  );
  defineGlobal("devicePixelRatio", env.devicePixelRatio || 1);
  defineGlobal("innerWidth", innerInfo.width || 1365);
  defineGlobal("innerHeight", innerInfo.height || 900);
  defineGlobal("outerWidth", outerInfo.width || innerInfo.width || 1365);
  defineGlobal("outerHeight", outerInfo.height || innerInfo.height || 900);

  const navigatorValues = {
    userAgent,
    appVersion: userAgent,
    language: nav.language || "pt-BR",
    languages: Array.isArray(nav.languages) && nav.languages.length ? nav.languages : ["pt-BR"],
    platform: nav.platform || "Win32",
    vendor: nav.vendor || "Google Inc.",
    hardwareConcurrency: nav.hardwareConcurrency || 20,
    deviceMemory: nav.deviceMemory,
    cookieEnabled: nav.cookieEnabled !== undefined ? nav.cookieEnabled : true,
    webdriver: nav.webdriver !== undefined ? nav.webdriver : false,
    doNotTrack: nav.doNotTrack || null,
    maxTouchPoints: nav.maxTouchPoints || 0,
    plugins: Array.isArray(nav.plugins) ? nav.plugins.map((name) => ({ name })) : [],
    mimeTypes: Array.isArray(nav.mimeTypes) ? nav.mimeTypes.map((type) => ({ type })) : [],
  };
  const navigatorFlags = input.navigator_flags || {};
  const navigatorProto = withToStringTag({}, "Navigator");
  const navigatorBase = Object.create(navigatorProto);
  for (const key of Object.keys(navigatorValues)) {
    if (key === "deviceMemory" && navigatorFlags.omit_device_memory) continue;
    if (key === "hardwareConcurrency" && navigatorFlags.omit_hardware_concurrency) continue;
    if (navigatorFlags.scalar_own_data === true || (navigatorFlags.device_memory_own_data === true && key === "deviceMemory")) {
      defineValue(navigatorBase, key, navigatorValues[key], true);
    } else {
      defineGetter(navigatorProto, key, () => navigatorValues[key], true);
    }
  }
  if (!navigatorFlags.omit_permissions) {
    defineGetter(navigatorProto, "permissions", () => makeLenient(withToStringTag({ query: nativeLike("query", () => Promise.resolve({ state: "prompt" })) }, "Permissions")), true);
  }
  if (!navigatorFlags.omit_service_worker) {
    defineGetter(navigatorProto, "serviceWorker", () => makeLenient(withToStringTag({}, "ServiceWorkerContainer")), true);
  }
  if (!navigatorFlags.omit_clipboard) {
    defineGetter(navigatorProto, "clipboard", () => makeLenient(withToStringTag({}, "Clipboard")), true);
  }
  if (!navigatorFlags.omit_gpu) {
    defineGetter(navigatorProto, "gpu", () => makeLenient(withToStringTag({}, "GPU")), true);
  }
  if (!navigatorFlags.omit_user_agent_data) {
    defineGetter(navigatorProto, "userAgentData", () => makeLenient(withToStringTag({ brands: [], mobile: false, platform: "Windows" }, "NavigatorUAData")), true);
  }
  defineValue(
    emulateCaptureRandomWrappers ? navigatorProto : navigatorBase,
    "joinAdInterestGroup",
    nativeLike("joinAdInterestGroup"),
    false
  );
  const navigatorObj = makeLenient(withToStringTag(navigatorBase, "Navigator"));
  defineGlobal("navigator", navigatorObj);

  const element = () =>
    makeLenient(withToStringTag({
      style: {},
      dataset: {},
      children: [],
      appendChild() {},
      removeChild() {},
      setAttribute() {},
      getAttribute() {
        return null;
      },
      addEventListener() {},
      removeEventListener() {},
      getBoundingClientRect() {
        return { x: 0, y: 0, width: 100, height: 20, top: 0, left: 0, right: 100, bottom: 20 };
      },
    }, "HTMLElement"));

  function Element() {}
  Element.prototype.getBoundingClientRect = nativeLike("getBoundingClientRect", function () {
    return { x: 0, y: 0, width: 100, height: 20, top: 0, left: 0, right: 100, bottom: 20 };
  });
  function HTMLCanvasElement() {}
  HTMLCanvasElement.prototype.toDataURL = nativeLike("toDataURL", () => "data:,");
  function CanvasRenderingContext2D() {}
  CanvasRenderingContext2D.prototype.getImageData = nativeLike("getImageData", () => ({ data: new Uint8ClampedArray(4) }));
  function WebGLRenderingContext() {}
  WebGLRenderingContext.prototype.getParameter = nativeLike("getParameter", () => null);
  defineGlobal("Element", Element);
  defineGlobal("HTMLCanvasElement", HTMLCanvasElement);
  defineGlobal("CanvasRenderingContext2D", CanvasRenderingContext2D);
  defineGlobal("WebGLRenderingContext", WebGLRenderingContext);
  defineGlobal("Worker", nativeLike("Worker", function Worker() {}));
  defineGlobal("OffscreenCanvas", nativeLike("OffscreenCanvas", function OffscreenCanvas() {}));
  defineGlobal("SharedArrayBuffer", undefined);
  defineGlobal("chrome", makeLenient(withToStringTag({ runtime: {} }, "Object"), "chrome"));
  defineGlobal("trustedTypes", makeLenient(withToStringTag({}, "TrustedTypePolicyFactory")));
  defineGlobal("cookieStore", makeLenient(withToStringTag({}, "CookieStore")));
  defineGlobal("CSS", makeLenient(withToStringTag({ supports: nativeLike("supports", () => true) }, "CSS")));

  const scriptSrcs =
    Array.isArray(documentInfo.scriptSrcs) && documentInfo.scriptSrcs.length
      ? documentInfo.scriptSrcs
      : [sdkUrl];
  const documentBase = {
    cookie: Array.isArray(storageInfo.cookieNames)
      ? storageInfo.cookieNames.map((name) => `${name}=1`).join("; ")
      : "",
    readyState: documentInfo.readyState || "complete",
    visibilityState: documentInfo.visibilityState || "visible",
    referrer: env.referrer || "https://chatgpt.com/",
    scripts: scriptSrcs.map((src) => ({ src })),
    documentElement: element(),
    body: element(),
    head: element(),
    createElement: nativeLike("createElement", element),
    querySelector: nativeLike("querySelector", function querySelector() {
      return null;
    }),
    querySelectorAll: nativeLike("querySelectorAll", function querySelectorAll() {
      return [];
    }),
    addEventListener() {},
    removeEventListener() {},
  };
  const keyHintStats = {
    document: applyKeyHints(documentBase, documentInfo.keys),
    window: {
      input_key_count: Array.isArray(windowInfo.keys) ? windowInfo.keys.length : 0,
      applied_key_count: 0,
      skipped_existing_count: 0,
      skipped_skiplist_count: 0,
      invalid_key_count: 0,
      error_count: 0,
    },
  };
  const documentObj = makeLenient(withToStringTag(documentBase, "HTMLDocument"));
  defineGlobal("document", documentObj);

  const EventTargetCtor = nativeLike("EventTarget", function EventTarget() {});
  const eventTargetProto = withToStringTag({}, "EventTarget");
  defineValue(eventTargetProto, "constructor", EventTargetCtor, false);
  defineValue(eventTargetProto, "addEventListener", nativeLike("addEventListener", function addEventListener() {}), true);
  defineValue(eventTargetProto, "dispatchEvent", nativeLike("dispatchEvent", function dispatchEvent() { return true; }), true);
  defineValue(eventTargetProto, "removeEventListener", nativeLike("removeEventListener", function removeEventListener() {}), true);
  defineValue(eventTargetProto, "when", nativeLike("when", function when() {}), true);
  defineGlobal("EventTarget", EventTargetCtor);

  const PerformanceCtor = nativeLike("Performance", function Performance() {});
  const performanceProto = withToStringTag(Object.create(eventTargetProto), "Performance");
  defineValue(performanceProto, "constructor", PerformanceCtor, false);
  defineValue(performanceProto, "clearMarks", nativeLike("clearMarks", function clearMarks() {}), true);
  defineValue(performanceProto, "clearMeasures", nativeLike("clearMeasures", function clearMeasures() {}), true);
  defineValue(performanceProto, "clearResourceTimings", nativeLike("clearResourceTimings", function clearResourceTimings() {}), true);
  defineValue(performanceProto, "eventCounts", makeLenient(withToStringTag({}, "EventCounts")), true);
  defineValue(performanceProto, "getEntries", nativeLike("getEntries", function getEntries() { return []; }), true);
  defineValue(performanceProto, "getEntriesByName", nativeLike("getEntriesByName", function getEntriesByName() { return []; }), true);
  defineValue(performanceProto, "getEntriesByType", nativeLike("getEntriesByType", function getEntriesByType() { return []; }), true);
  defineValue(performanceProto, "interactionCount", 0, true);
  defineValue(performanceProto, "mark", nativeLike("mark", function mark() {}), true);
  defineValue(performanceProto, "measure", nativeLike("measure", function measure() {}), true);
  defineValue(
    performanceProto,
    "memory",
    perfInfo.memory || { jsHeapSizeLimit: 4294705152, totalJSHeapSize: 81700000, usedJSHeapSize: 74300000 },
    true
  );
  defineValue(performanceProto, "navigation", makeLenient(withToStringTag({}, "PerformanceNavigation")), true);
  defineValue(performanceProto, "now", nativeLike("now", function now() { return nextPerformanceNow(); }), true);
  defineValue(performanceProto, "onresourcetimingbufferfull", null, true);
  defineValue(performanceProto, "setResourceTimingBufferSize", nativeLike("setResourceTimingBufferSize", function setResourceTimingBufferSize() {}), true);
  defineValue(performanceProto, "timeOrigin", perfInfo.timeOrigin || now, true);
  defineValue(performanceProto, "timing", makeLenient(withToStringTag({}, "PerformanceTiming")), true);
  defineValue(performanceProto, "toJSON", nativeLike("toJSON", function toJSON() { return {}; }), true);
  const performanceBase = Object.create(performanceProto);
  defineGlobal("Performance", PerformanceCtor);
  defineGlobal("performance", makeLenient(withToStringTag(performanceBase, "Performance")));

  const CryptoCtor = nativeLike("Crypto", function Crypto() {});
  const cryptoProto = withToStringTag({}, "Crypto");
  defineValue(cryptoProto, "constructor", CryptoCtor, false);
  const cryptoBase = Object.create(cryptoProto);
  defineGlobal("Crypto", CryptoCtor);
  const getRandomValuesFn = nativeLike(
    emulateCaptureRandomWrappers ? "wrappedGetRandomValues" : "getRandomValues",
    function getRandomValues(arr) {
        const fixture = getRandomValuesFixtures[getRandomValuesIndex++];
        if (fixture && arr && typeof arr.byteLength === "number") {
          const view = new Uint8Array(arr.buffer, arr.byteOffset || 0, arr.byteLength);
          view.set(fixture.subarray(0, view.length));
          if (fixture.length < view.length) {
            for (let i = fixture.length; i < view.length; i++) view[i] = (i * 73 + 41) & 0xff;
          }
        } else {
          for (let i = 0; i < arr.length; i++) arr[i] = (i * 73 + 41) & 0xff;
        }
        randomProbe.stats.crypto_getRandomValues++;
        const entry = globalThis.__openReverseLabRecordRandomTrace({
          source: "crypto.getRandomValues",
          call: randomProbe.stats.crypto_getRandomValues,
          array_type: arr && arr.constructor ? arr.constructor.name : typeof arr,
          length: arr && typeof arr.length === "number" ? arr.length : null,
          byte_length: arr && typeof arr.byteLength === "number" ? arr.byteLength : null,
        });
        const prefix = sha256PrefixBytes(arr);
        if (prefix) entry.bytes_sha256_prefix = prefix;
        return arr;
      },
    emulateCaptureRandomWrappers ? syntheticWrapperSource("crypto.getRandomValues", 1224) : null
  );
  defineValue(emulateCaptureRandomWrappers ? cryptoBase : cryptoProto, "getRandomValues", getRandomValuesFn, !emulateCaptureRandomWrappers);
  if (emulateCaptureRandomWrappers) {
    defineValue(cryptoProto, "getRandomValues", nativeLike("getRandomValues"), true);
  }
  const randomUUIDFn = nativeLike(
    emulateCaptureRandomWrappers ? "wrappedRandomUUID" : "randomUUID",
    function randomUUID() {
        const value =
          randomUuidIndex < randomUuidValues.length
            ? randomUuidValues[randomUuidIndex++]
            : randomUuidValue;
        randomProbe.stats.crypto_randomUUID++;
        const entry = globalThis.__openReverseLabRecordRandomTrace({
          source: "crypto.randomUUID",
          call: randomProbe.stats.crypto_randomUUID,
          result_type: "string",
          result_length: value.length,
        });
        entry.result_sha256_prefix = sha256PrefixString(value);
        return value;
      },
    emulateCaptureRandomWrappers ? syntheticWrapperSource("crypto.randomUUID", 722) : null
  );
  defineValue(emulateCaptureRandomWrappers ? cryptoBase : cryptoProto, "randomUUID", randomUUIDFn, !emulateCaptureRandomWrappers);
  if (emulateCaptureRandomWrappers) {
    defineValue(cryptoProto, "randomUUID", nativeLike("randomUUID"), true);
  }
  defineValue(
    cryptoProto,
    "subtle",
    makeLenient(withToStringTag({ digest: nativeLike("digest", (algorithm, data) => nodeCrypto.webcrypto.subtle.digest(algorithm, data)) }, "SubtleCrypto")),
    true
  );
  defineGlobal("crypto", makeLenient(cryptoBase, "Crypto"));

  const localStore = {};
  for (const key of storageInfo.localStorageKeys || []) {
    if (typeof key === "string") localStore[key] = "1";
  }
  defineGlobal(
    "localStorage",
    makeLenient({
      getItem(k) {
        return Object.prototype.hasOwnProperty.call(localStore, k) ? localStore[k] : null;
      },
      setItem(k, v) {
        localStore[k] = String(v);
      },
      removeItem(k) {
        delete localStore[k];
      },
      clear() {
        for (const k of Object.keys(localStore)) delete localStore[k];
      },
    }, "localStorage")
  );
  const sessionStore = {};
  for (const key of storageInfo.sessionStorageKeys || []) {
    if (typeof key === "string") sessionStore[key] = "1";
  }
  defineGlobal(
    "sessionStorage",
    makeLenient({
      getItem(k) {
        return Object.prototype.hasOwnProperty.call(sessionStore, k) ? sessionStore[k] : null;
      },
      setItem(k, v) {
        sessionStore[k] = String(v);
      },
      removeItem(k) {
        delete sessionStore[k];
      },
      clear() {
        for (const k of Object.keys(sessionStore)) delete sessionStore[k];
      },
    }, "sessionStorage")
  );

  defineGlobal("atob", (s) => Buffer.from(s, "base64").toString("binary"));
  defineGlobal("btoa", (s) => Buffer.from(s, "binary").toString("base64"));
  defineGlobal("TextEncoder", TextEncoder);
  defineGlobal("TextDecoder", TextDecoder);
  const NativeDate = Date;
  function FixedDate(...args) {
    if (!(this instanceof FixedDate)) {
      return (args.length ? new NativeDate(...args) : new NativeDate(fixedTimeMs)).toString();
    }
    return args.length ? new NativeDate(...args) : new NativeDate(fixedTimeMs);
  }
  Object.setPrototypeOf(FixedDate, NativeDate);
  FixedDate.prototype = NativeDate.prototype;
  FixedDate.now = () => fixedTimeMs;
  FixedDate.parse = NativeDate.parse;
  FixedDate.UTC = NativeDate.UTC;
  defineGlobal("Date", FixedDate);
  defineGlobal("Math", Object.create(Math, {
    random: {
      value: nativeLike(
        emulateCaptureRandomWrappers ? "wrappedMathRandom" : "random",
        function random() {
        const value =
          mathRandomIndex < mathRandomValues.length
            ? mathRandomValues[mathRandomIndex++]
            : mathRandomValue;
        randomProbe.stats.math_random++;
        const entry = globalThis.__openReverseLabRecordRandomTrace({
          source: "Math.random",
          call: randomProbe.stats.math_random,
          result_type: "number",
          result_string_length: String(value).length,
        });
        entry.result_sha256_prefix = sha256PrefixString(value);
        return value;
      },
        emulateCaptureRandomWrappers ? syntheticWrapperSource("Math.random", 644) : null
      ),
      configurable: true,
      writable: true,
    },
  }));
  if (env.date_string) {
    const dateString = String(env.date_string);
    Date.prototype.toString = nativeLike("toString", function toString() {
      return dateString;
    });
  }
  if (env.timezone || env.locale) {
    const originalResolvedOptions = Intl.DateTimeFormat.prototype.resolvedOptions;
    Intl.DateTimeFormat.prototype.resolvedOptions = nativeLike("resolvedOptions", function resolvedOptions() {
      const options = originalResolvedOptions.call(this);
      if (env.timezone) options.timeZone = env.timezone;
      if (env.locale) options.locale = env.locale;
      return options;
    });
  }
  defineGlobal("MessageChannel", MessageChannel);
  defineGlobal("requestIdleCallback", (cb) =>
    setTimeout(() => {
      const replay = globalThis.__openReverseLabFirstRequirementsIdleReplay;
      if (
        replay &&
        replay.active === true &&
        replay.applied !== true &&
        typeof replay.burn_count === "number" &&
        replay.burn_count > 0
      ) {
        for (let i = 0; i < replay.burn_count; i++) Math.random();
        replay.burns_applied = (replay.burns_applied || 0) + replay.burn_count;
        replay.applied = true;
      }
      cb({ didTimeout: false, timeRemaining: () => requestIdleTimeRemainingMs });
    }, 0)
  );
  defineGlobal("cancelIdleCallback", clearTimeout);
  defineGlobal("addEventListener", () => {});
  defineGlobal("removeEventListener", () => {});
  defineGlobal("dispatchEvent", () => true);
  defineGlobal("history", makeLenient({ pushState() {}, replaceState() {} }, "History"));

  for (const [k, v] of Object.entries(input.so_state || {})) {
    defineGlobal(k, v);
  }
  if (Array.isArray(windowInfo.keys)) {
    for (const key of windowInfo.keys) {
      if (typeof key !== "string" || !key) {
        keyHintStats.window.invalid_key_count++;
        continue;
      }
      if (WINDOW_KEY_SKIP.has(key)) {
        keyHintStats.window.skipped_skiplist_count++;
        continue;
      }
      if (Object.prototype.hasOwnProperty.call(globalThis, key)) {
        keyHintStats.window.skipped_existing_count++;
        continue;
      }
      try {
        const keyHintLabel = `window-key-hint:${key.length}:${sha256PrefixString(key)}`;
        defineGlobal(key, makeLenient({}, keyHintLabel));
        keyHintStats.window.applied_key_count++;
      } catch {
        keyHintStats.window.error_count++;
      }
    }
  }
  installObjectKeysOverride(input.object_key_overrides || env.objectKeyOverrides);
  globalThis.__openReverseLabKeyHintStats = keyHintStats;
}

function patchSdk(src, vmTimeoutMs) {
  let out = src;
  out = out.replace(/\),500\),bn/g, `),${vmTimeoutMs}),bn`);
  out = out.replace(/\}\),6e4\)/g, "}),12e4)");
  const anchor = "t.token=ye,t";
  if (!out.includes(anchor)) {
    throw new Error(`SDK patch anchor not found: ${anchor}`);
  }
  const patchCode =
    "(globalThis.__sdk_P=P," +
    "globalThis.__openReverseLabSummarizeSdkState&&globalThis.__openReverseLabSummarizeSdkState(P)," +
    "globalThis.__sdk_internal={P,_n,jt,Nt,_,Rt,Tt,D,$,I}," +
    "globalThis.__sdk_gen_t=(r,dx)=>_n(r,dx)),";
  return out.replace(anchor, patchCode + anchor);
}

function applySdkStateOverrides(overrides) {
  if (!overrides || typeof overrides !== "object") return { applied_keys: [] };
  const internal = globalThis.__sdk_internal;
  const P = internal && internal.P;
  const applied = [];
  if (!P || typeof P !== "object") return { applied_keys: applied, sdk_state_present: false };
  for (const key of ["sid", "requirementsSeed", "errorPrefix", "maxAttempts"]) {
    if (!(key in overrides)) continue;
    if (key !== "maxAttempts" && (typeof overrides[key] !== "string" || !overrides[key])) continue;
    if (key === "maxAttempts" && !["number", "string"].includes(typeof overrides[key])) continue;
    try {
      P[key] = overrides[key];
      applied.push(key);
    } catch {}
  }
  summarizeSdkState(P);
  return { applied_keys: applied, sdk_state_present: true };
}

function summarizeVmResult(value) {
  const type = typeof value;
  const out = { type };
  if (type === "string") {
    out.length = value.length;
    out.sha256_prefix = nodeCrypto.createHash("sha256").update(value, "utf8").digest("hex").slice(0, 16);
  }
  return out;
}

function installAnswerLoopProbe(P) {
  try {
    if (!P || typeof P !== "object" || typeof P._runCheck !== "function") return false;
    if (P._runCheck.__openReverseLabAnswerLoopWrapped) return true;
    const original = P._runCheck;
    const store = Array.isArray(globalThis.__openReverseLabAnswerLoopTrace)
      ? globalThis.__openReverseLabAnswerLoopTrace
      : [];
    globalThis.__openReverseLabAnswerLoopTrace = store;
    const stats =
      globalThis.__openReverseLabAnswerLoopStats &&
      typeof globalThis.__openReverseLabAnswerLoopStats === "object"
        ? globalThis.__openReverseLabAnswerLoopStats
        : { trace_index: 0 };
    stats.wrapped = true;
    globalThis.__openReverseLabAnswerLoopStats = stats;
    const wrapped = function openReverseLabRunCheckProbe(...args) {
      const beforePerfCursor = performanceNowTraceCursor();
      const activeLabel =
        typeof globalThis.__openReverseLabActivePerformanceLabel === "string"
          ? globalThis.__openReverseLabActivePerformanceLabel
          : null;
      let result;
      let thrown;
      let forcedMiss = false;
      let originalHit = false;
      const attemptIndex = Number.isFinite(Number(args[4])) ? Number(args[4]) : null;
      const minHitAttempts =
        globalThis.__openReverseLabAnswerLoopMinHitAttempts &&
        typeof globalThis.__openReverseLabAnswerLoopMinHitAttempts === "object"
          ? globalThis.__openReverseLabAnswerLoopMinHitAttempts
          : {};
      const minHitAttempt =
        activeLabel && Number.isFinite(Number(minHitAttempts[activeLabel]))
          ? Number(minHitAttempts[activeLabel])
          : null;
      const forcedElapsedConfig =
        activeLabel &&
        globalThis.__openReverseLabAnswerLoopForcedElapsed &&
        typeof globalThis.__openReverseLabAnswerLoopForcedElapsed === "object"
          ? globalThis.__openReverseLabAnswerLoopForcedElapsed[activeLabel]
          : null;
      const forcedElapsedApplies =
        forcedElapsedConfig &&
        attemptIndex !== null &&
        attemptIndex === forcedElapsedConfig.attempt &&
        Number.isFinite(Number(forcedElapsedConfig.elapsed_ms));
      let forcedElapsedApplied = false;
      let originalPerformanceNowDescriptor = null;
      try {
        if (forcedElapsedApplies && typeof performance !== "undefined" && performance) {
          const forcedNow = Number(args[0]) + Number(forcedElapsedConfig.elapsed_ms);
          if (Number.isFinite(forcedNow)) {
            try {
              originalPerformanceNowDescriptor = Object.getOwnPropertyDescriptor(performance, "now");
              Object.defineProperty(performance, "now", {
                configurable: true,
                writable: true,
                value: function openReverseLabForcedElapsedNow() {
                  return forcedNow;
                },
              });
              forcedElapsedApplied = true;
            } catch {}
          }
        }
        result = original.apply(this, args);
        originalHit = typeof result === "string" && result.length > 0;
        if (
          originalHit &&
          minHitAttempt !== null &&
          attemptIndex !== null &&
          attemptIndex < minHitAttempt
        ) {
          result = "";
          forcedMiss = true;
        }
        return result;
      } catch (error) {
        thrown = error;
        throw error;
      } finally {
        if (forcedElapsedApplied) {
          try {
            if (originalPerformanceNowDescriptor) {
              Object.defineProperty(performance, "now", originalPerformanceNowDescriptor);
            } else {
              delete performance.now;
            }
          } catch {}
        }
        try {
          const perfWindow = performanceNowTraceWindowSummary("_runCheck", beforePerfCursor);
          const resultSummary = thrown
            ? { type: "error", string_length: String(thrown).length }
            : summarizeVmResult(result);
          const entry = {
            index: typeof stats.trace_index === "number" ? stats.trace_index++ : store.length,
            active_label: activeLabel,
            method: "_runCheck",
            attempt_index: attemptIndex,
            min_hit_attempt: minHitAttempt,
            original_hit: originalHit,
            forced_miss: forcedMiss,
            forced_elapsed_applied: forcedElapsedApplied,
            forced_elapsed_ms: forcedElapsedApplied ? Number(forcedElapsedConfig.elapsed_ms) : null,
            seed: primitiveShape(args[1]),
            difficulty: primitiveShape(args[2]),
            result_type: resultSummary.type,
            result_length: resultSummary.length,
            result_sha256_prefix: resultSummary.sha256_prefix,
            hit: typeof result === "string" && result.length > 0,
            performance_now_trace: perfWindow,
          };
          store.push(entry);
          if (store.length > 20000) store.splice(0, store.length - 20000);
        } catch {}
      }
    };
    wrapped.__openReverseLabAnswerLoopWrapped = true;
    try {
      wrapped.toString = () => Function.prototype.toString.call(original);
    } catch {}
    P._runCheck = wrapped;
    return true;
  } catch {
    return false;
  }
}

function summarizeSoGlobals() {
  const state = {};
  for (const key of Object.keys(globalThis)) {
    if (key.startsWith("__oai_so_")) state[key] = globalThis[key];
  }
  const typeCounts = {};
  const perKey = {};
  let numberCount = 0;
  let zeroNumberCount = 0;
  let nullCount = 0;
  for (const [key, value] of Object.entries(state)) {
    const type = value === null ? "null" : typeof value;
    typeCounts[type] = (typeCounts[type] || 0) + 1;
    const item = { type };
    if (value === null) {
      nullCount += 1;
    } else if (typeof value === "number") {
      numberCount += 1;
      if (value === 0) zeroNumberCount += 1;
      item.zero = value === 0;
      item.integer = Number.isInteger(value);
      item.string_length = String(value).length;
    } else {
      item.truthy = Boolean(value);
      item.string_length = String(value).length;
    }
    perKey[key] = item;
  }
  return {
    key_count: Object.keys(state).length,
    keys: Object.keys(state).sort(),
    type_counts: typeCounts,
    number_count: numberCount,
    zero_number_count: zeroNumberCount,
    null_count: nullCount,
    per_key: perKey,
  };
}

function binaryStringFromBase64(value) {
  if (typeof value !== "string" || !value) return null;
  try {
    return Buffer.from(value, "base64").toString("binary");
  } catch {
    return null;
  }
}

function xorString(value, key) {
  if (typeof value !== "string" || typeof key !== "string" || !key.length) return null;
  let out = "";
  for (let i = 0; i < value.length; i++) {
    out += String.fromCharCode(value.charCodeAt(i) ^ key.charCodeAt(i % key.length));
  }
  return out;
}

function summarizeTurnstileVmPreflight(resp, dx, internal) {
  const out = {
    present: true,
    raw_values_printed: false,
    weakmap_hit: false,
    key: { type: "undefined" },
    dx: summarizeVmResult(dx),
    decode: {
      base64_ok: false,
      xor_ok: false,
      json_ok: false,
    },
  };
  let key = null;
  try {
    key = internal && typeof internal.$ === "function" ? internal.$(resp ?? {}) : null;
    out.weakmap_hit = typeof key === "string" && key.length > 0;
    out.key = summarizeAnswerValue(key);
  } catch (error) {
    out.key_error_type = error && error.name ? String(error.name) : "Error";
  }
  const binary = binaryStringFromBase64(dx);
  if (binary === null) {
    out.decode.error_stage = "base64";
    return out;
  }
  out.decode.base64_ok = true;
  out.decode.binary_length = binary.length;
  out.decode.binary_sha256_prefix = sha256PrefixString(binary);
  if (typeof key !== "string" || !key.length) {
    out.decode.error_stage = "weakmap_key";
    return out;
  }
  let decoded = null;
  try {
    decoded =
      internal && typeof internal.Rt === "function"
        ? internal.Rt(binary, String(key))
        : xorString(binary, String(key));
    if (typeof decoded !== "string") throw new Error("decoded value is not string");
    out.decode.xor_ok = true;
    out.decode.decoded_length = decoded.length;
    out.decode.decoded_sha256_prefix = sha256PrefixString(decoded);
  } catch (error) {
    out.decode.error_stage = "xor";
    out.decode.error_type = error && error.name ? String(error.name) : "Error";
    return out;
  }
  let queue = null;
  try {
    queue = JSON.parse(decoded);
    out.decode.json_ok = true;
  } catch (error) {
    out.decode.error_stage = "json";
    out.decode.error_type = error && error.name ? String(error.name) : "Error";
    return out;
  }
  const instructions = Array.isArray(queue) ? queue : [];
  const opcodeHistogram = {};
  const arityHistogram = {};
  const operandTypeCounts = {};
  const stringOperandSamples = [];
  const knownOpcodes = new Set([
    "0", "1", "2", "3", "4", "5", "6", "7", "8", "10", "11", "12", "13", "14", "15", "17",
    "18", "19", "20", "21", "22", "23", "24", "25", "26", "27", "28", "29", "30", "33", "34", "35",
  ]);
  let integerOpcodeCount = 0;
  let nonIntegerOpcodeCount = 0;
  let knownOpcodeCount = 0;
  let unknownOpcodeCount = 0;
  let nestedArrayOperandCount = 0;
  let objectOperandCount = 0;
  for (const instruction of instructions) {
    if (!Array.isArray(instruction) || instruction.length === 0) continue;
    const opcode = instruction[0];
    const opcodeKey = typeof opcode === "number" && Number.isFinite(opcode) ? String(opcode) : typeof opcode;
    if (typeof opcode === "number" && Number.isInteger(opcode)) integerOpcodeCount++;
    else nonIntegerOpcodeCount++;
    if (knownOpcodes.has(opcodeKey)) knownOpcodeCount++;
    else unknownOpcodeCount++;
    opcodeHistogram[opcodeKey] = (opcodeHistogram[opcodeKey] || 0) + 1;
    const arity = Math.max(0, instruction.length - 1);
    arityHistogram[String(arity)] = (arityHistogram[String(arity)] || 0) + 1;
    for (let index = 1; index < instruction.length; index++) {
      const operand = instruction[index];
      const type = Array.isArray(operand) ? "array" : operand === null ? "null" : typeof operand;
      operandTypeCounts[type] = (operandTypeCounts[type] || 0) + 1;
      if (Array.isArray(operand)) nestedArrayOperandCount++;
      else if (operand && typeof operand === "object") objectOperandCount++;
      if (typeof operand === "string" && stringOperandSamples.length < 24) {
        stringOperandSamples.push({
          opcode: opcodeKey,
          operand_index: index,
          length: operand.length,
          sha256_prefix: sha256PrefixString(operand),
        });
      }
    }
  }
  out.queue = {
    type: Array.isArray(queue) ? "array" : typeof queue,
    instruction_count: instructions.length,
    opcode_histogram: opcodeHistogram,
    arity_histogram: arityHistogram,
    operand_type_counts: operandTypeCounts,
    integer_opcode_count: integerOpcodeCount,
    non_integer_opcode_count: nonIntegerOpcodeCount,
    known_opcode_count: knownOpcodeCount,
    unknown_opcode_count: unknownOpcodeCount,
    nested_array_operand_count: nestedArrayOperandCount,
    object_operand_count: objectOperandCount,
    string_operand_sample_count: stringOperandSamples.length,
    string_operand_samples: stringOperandSamples,
  };
  return out;
}

function knownTurnstileOpcodeSet() {
  return new Set([
    "0", "1", "2", "3", "4", "5", "6", "7", "8", "10", "11", "12", "13", "14", "15", "17",
    "18", "19", "20", "21", "22", "23", "24", "25", "26", "27", "28", "29", "30", "33", "34", "35",
  ]);
}

function incrementCount(target, key) {
  const safeKey = typeof key === "string" && key.length ? key : String(key);
  target[safeKey] = (target[safeKey] || 0) + 1;
}

function installTurnstileVmExecutionTrace(enabled, options = {}) {
  const trace = {
    enabled: enabled === true,
    installed: false,
    raw_values_printed: false,
    map_get_count: 0,
    map_set_count: 0,
    array_shift_count: 0,
    instruction_shift_count: 0,
    numeric_get_count: 0,
    function_get_count: 0,
    numeric_set_count: 0,
    map_instance_count: 0,
    integer_opcode_count: 0,
    non_integer_opcode_count: 0,
    known_opcode_count: 0,
    unknown_opcode_count: 0,
    shifted_opcode_histogram: {},
    function_get_key_histogram: {},
    numeric_get_key_histogram: {},
    numeric_set_key_histogram: {},
    numeric_set_key_value_type_histogram: {},
    numeric_set_map_key_value_type_histogram: {},
    numeric_set_key_map_histogram: {},
    map_get_instance_histogram: {},
    map_set_instance_histogram: {},
    function_get_value_origin_histogram: {},
    map_set_function_value_origin_histogram: {},
    map_set_samples: [],
    get_key_type_counts: {},
    set_key_type_counts: {},
    set_value_type_counts: {},
    map_value_replay_applied_count: 0,
    map_value_replay_miss_count: 0,
    window_property_access_trace: [],
  };
  const mapValueReplay = options.map_value_replay && typeof options.map_value_replay === "object"
    ? options.map_value_replay
    : null;
  const windowPropertyAccessTraceEnabled = options.window_property_access_trace === true;
  if (enabled !== true) {
    return { trace, restore() {} };
  }
  const knownOpcodes = knownTurnstileOpcodeSet();
  const mapGetDescriptor = Object.getOwnPropertyDescriptor(Map.prototype, "get");
  const mapSetDescriptor = Object.getOwnPropertyDescriptor(Map.prototype, "set");
  const arrayShiftDescriptor = Object.getOwnPropertyDescriptor(Array.prototype, "shift");
  const originalMapGet = Map.prototype.get;
  const originalMapSet = Map.prototype.set;
  const originalArrayShift = Array.prototype.shift;
  const mapIds = new WeakMap();
  let nextMapId = 0;
  let restored = false;
  const mapIdFor = (value) => {
    try {
      if (!value || typeof value !== "object") return null;
      if (!mapIds.has(value)) {
        nextMapId += 1;
        mapIds.set(value, nextMapId);
        trace.map_instance_count = nextMapId;
      }
      return mapIds.get(value);
    } catch {
      return null;
    }
  };
  try {
    Object.defineProperty(Map.prototype, "get", {
      configurable: true,
      writable: true,
      value: function openReverseLabMapGetTrace(key) {
        const value = originalMapGet.apply(this, arguments);
        try {
          trace.map_get_count++;
          const mapId = mapIdFor(this);
          if (mapId !== null) incrementCount(trace.map_get_instance_histogram, String(mapId));
          const keyType = key === null ? "null" : typeof key;
          incrementCount(trace.get_key_type_counts, keyType);
          if (typeof key === "number" && Number.isFinite(key)) {
            const keyString = String(key);
            trace.numeric_get_count++;
            incrementCount(trace.numeric_get_key_histogram, keyString);
            if (typeof value === "function") {
              trace.function_get_count++;
              incrementCount(trace.function_get_key_histogram, keyString);
              const origin = lenientOriginFor(value);
              if (origin) {
                incrementCount(
                  trace.function_get_value_origin_histogram,
                  `${origin.family}:${origin.role}:${origin.mode}`
                );
              }
            }
          }
        } catch {}
        return value;
      },
    });
    Object.defineProperty(Map.prototype, "set", {
      configurable: true,
      writable: true,
      value: function openReverseLabMapSetTrace(key, value) {
        let replayed = false;
        try {
          trace.map_set_count++;
          const mapId = mapIdFor(this);
          if (mapId !== null) incrementCount(trace.map_set_instance_histogram, String(mapId));
          const keyType = key === null ? "null" : typeof key;
          const valueType = Array.isArray(value) ? "array" : value === null ? "null" : typeof value;
          incrementCount(trace.set_key_type_counts, keyType);
          incrementCount(trace.set_value_type_counts, valueType);
          if (typeof key === "number" && Number.isFinite(key)) {
            const keyString = String(key);
            trace.numeric_set_count++;
            incrementCount(trace.numeric_set_key_histogram, keyString);
            const valueTypeByKey = trace.numeric_set_key_value_type_histogram[keyString] || {};
            trace.numeric_set_key_value_type_histogram[keyString] = valueTypeByKey;
            incrementCount(valueTypeByKey, valueType);
            const mapKeyString = mapId === null ? `unknown:${keyString}` : `${mapId}:${keyString}`;
            const valueTypeByMapKey = trace.numeric_set_map_key_value_type_histogram[mapKeyString] || {};
            trace.numeric_set_map_key_value_type_histogram[mapKeyString] = valueTypeByMapKey;
            incrementCount(valueTypeByMapKey, valueType);
            const mapHistogram = trace.numeric_set_key_map_histogram[keyString] || {};
            trace.numeric_set_key_map_histogram[keyString] = mapHistogram;
            incrementCount(mapHistogram, mapId === null ? "unknown" : String(mapId));
            // Map value replay: override value if replay entry matches
            if (
              mapValueReplay &&
              globalThis.__openReverseLabMapValueReplayActive &&
              mapId !== null &&
              typeof value === "function"
            ) {
              const replayMap = mapValueReplay[String(mapId)];
              if (replayMap && Object.prototype.hasOwnProperty.call(replayMap, keyString)) {
                const replayEntry = replayMap[keyString];
                if (replayEntry && typeof replayEntry === "object" && "value" in replayEntry) {
                  value = replayEntry.value;
                  replayed = true;
                  trace.map_value_replay_applied_count++;
                }
              }
            }
            if (trace.map_set_samples.length < 500) {
              const sample = {
                index: trace.map_set_count - 1,
                map_id: mapId,
                key: keyString,
                key_type: keyType,
                value_type: replayed ? (Array.isArray(value) ? "array" : value === null ? "null" : typeof value) : valueType,
                replayed,
              };
              try {
                if (typeof this.size === "number") sample.map_size_before = this.size;
              } catch {}
              if (typeof value === "string") {
                sample.value_length = value.length;
                sample.value_sha256_prefix = sha256PrefixString(value);
              } else if (typeof value === "number") {
                sample.value_string_length = String(value).length;
                sample.value_integer = Number.isInteger(value);
                sample.value_zero = Object.is(value, 0);
              } else if (typeof value === "function") {
                sample.value_constructor = value.constructor && value.constructor.name ? String(value.constructor.name) : null;
                try {
                  sample.value_name_length = value.name ? String(value.name).length : 0;
                  sample.value_name_sha256_prefix = sha256PrefixString(value.name || "");
                } catch {}
                const origin = lenientOriginFor(value);
                if (origin) {
                  sample.value_origin = origin;
                  incrementCount(
                    trace.map_set_function_value_origin_histogram,
                    `${origin.family}:${origin.role}:${origin.mode}`
                  );
                }
              } else if (value && typeof value === "object") {
                sample.value_constructor = value.constructor && value.constructor.name ? String(value.constructor.name) : null;
                try {
                  const keys = Object.keys(value);
                  sample.value_key_count = keys.length;
                  sample.value_keys_sha256_prefix = sha256PrefixString(keys.join("\n"));
                } catch {}
              }
              trace.map_set_samples.push(sample);
            }
          }
        } catch {}
        return originalMapSet.apply(this, arguments);
      },
    });
    Object.defineProperty(Array.prototype, "shift", {
      configurable: true,
      writable: true,
      value: function openReverseLabArrayShiftTrace() {
        const value = originalArrayShift.apply(this, arguments);
        try {
          trace.array_shift_count++;
          if (Array.isArray(value) && value.length > 0) {
            const opcode = value[0];
            if (typeof opcode === "number" && Number.isFinite(opcode)) {
              const opcodeKey = String(opcode);
              trace.instruction_shift_count++;
              incrementCount(trace.shifted_opcode_histogram, opcodeKey);
              if (Number.isInteger(opcode)) trace.integer_opcode_count++;
              else trace.non_integer_opcode_count++;
              if (knownOpcodes.has(opcodeKey)) trace.known_opcode_count++;
              else trace.unknown_opcode_count++;
            }
          }
        } catch {}
        return value;
      },
    });
    trace.installed = true;
  } catch (error) {
    trace.error_type = error && error.name ? String(error.name) : "Error";
  }
  return {
    trace,
    restore() {
      if (restored) return;
      restored = true;
      try {
        if (mapGetDescriptor) Object.defineProperty(Map.prototype, "get", mapGetDescriptor);
        else Map.prototype.get = originalMapGet;
      } catch {}
      try {
        if (mapSetDescriptor) Object.defineProperty(Map.prototype, "set", mapSetDescriptor);
        else Map.prototype.set = originalMapSet;
      } catch {}
      try {
        if (arrayShiftDescriptor) Object.defineProperty(Array.prototype, "shift", arrayShiftDescriptor);
        else Array.prototype.shift = originalArrayShift;
      } catch {}
    },
  };
}

function fnShape(fn) {
  try {
    const source = Function.prototype.toString.call(fn);
    return {
      type: typeof fn,
      ctor: fn && fn.constructor && fn.constructor.name ? fn.constructor.name : null,
      source_len: source.length,
      native: source.includes("[native code]"),
    };
  } catch (error) {
    return { type: typeof fn, error: String(error) };
  }
}

function descriptorShape(obj, prop) {
  try {
    let cur = obj;
    let depth = 0;
    while (cur && depth < 6) {
      const desc = Object.getOwnPropertyDescriptor(cur, prop);
      if (desc) {
        return {
          depth,
          enumerable: !!desc.enumerable,
          configurable: !!desc.configurable,
          writable: "writable" in desc ? !!desc.writable : null,
          has_get: typeof desc.get === "function",
          has_set: typeof desc.set === "function",
          value_type: "value" in desc ? typeof desc.value : null,
          getter_shape: typeof desc.get === "function" ? fnShape(desc.get) : null,
        };
      }
      cur = Object.getPrototypeOf(cur);
      depth++;
    }
    return null;
  } catch (error) {
    return { error: String(error) };
  }
}

function protoKeys(obj, maxDepth = 4) {
  const out = [];
  try {
    let cur = obj;
    for (let depth = 0; cur && depth < maxDepth; depth++, cur = Object.getPrototypeOf(cur)) {
      const keys = Object.getOwnPropertyNames(cur).slice(0, 200);
      out.push({
        depth,
        tag: Object.prototype.toString.call(cur),
        ctor: cur && cur.constructor && cur.constructor.name ? cur.constructor.name : null,
        key_count: keys.length,
        keys,
      });
    }
  } catch (error) {
    out.push({ error: String(error) });
  }
  return out;
}

function globalType(name) {
  try {
    return typeof globalThis[name];
  } catch {
    return "undefined";
  }
}

function summarizeFeatureShape() {
  const fnPaths = {
    "Math.random": typeof Math !== "undefined" && Math.random,
    "crypto.getRandomValues": typeof crypto !== "undefined" && crypto && crypto.getRandomValues,
    "crypto.randomUUID": typeof crypto !== "undefined" && crypto && crypto.randomUUID,
    "crypto.subtle.digest": typeof crypto !== "undefined" && crypto && crypto.subtle && crypto.subtle.digest,
    "Date.prototype.toString": Date.prototype.toString,
    "Intl.DateTimeFormat.prototype.resolvedOptions": Intl.DateTimeFormat.prototype.resolvedOptions,
    "document.createElement": typeof document !== "undefined" && document.createElement,
    "document.querySelector": typeof document !== "undefined" && document.querySelector,
    "Element.prototype.getBoundingClientRect":
      typeof Element !== "undefined" && Element.prototype && Element.prototype.getBoundingClientRect,
    "HTMLCanvasElement.prototype.toDataURL":
      typeof HTMLCanvasElement !== "undefined" && HTMLCanvasElement.prototype && HTMLCanvasElement.prototype.toDataURL,
    "CanvasRenderingContext2D.prototype.getImageData":
      typeof CanvasRenderingContext2D !== "undefined" &&
      CanvasRenderingContext2D.prototype &&
      CanvasRenderingContext2D.prototype.getImageData,
    "WebGLRenderingContext.prototype.getParameter":
      typeof WebGLRenderingContext !== "undefined" &&
      WebGLRenderingContext.prototype &&
      WebGLRenderingContext.prototype.getParameter,
    "navigator.permissions.query":
      typeof navigator !== "undefined" && navigator.permissions && navigator.permissions.query,
    "CSS.supports": typeof CSS !== "undefined" && CSS.supports,
  };
  const functions = {};
  for (const [name, fn] of Object.entries(fnPaths)) functions[name] = fnShape(fn);

  return {
    tags: {
      window: typeof window !== "undefined" ? Object.prototype.toString.call(window) : null,
      document: typeof document !== "undefined" ? Object.prototype.toString.call(document) : null,
      navigator: typeof navigator !== "undefined" ? Object.prototype.toString.call(navigator) : null,
      screen: typeof screen !== "undefined" ? Object.prototype.toString.call(screen) : null,
      performance: typeof performance !== "undefined" ? Object.prototype.toString.call(performance) : null,
      crypto: typeof crypto !== "undefined" ? Object.prototype.toString.call(crypto) : null,
    },
    feature_flags: {
      chrome: globalType("chrome"),
      trustedTypes: globalType("trustedTypes"),
      Worker: globalType("Worker"),
      SharedArrayBuffer: globalType("SharedArrayBuffer"),
      OffscreenCanvas: globalType("OffscreenCanvas"),
      WebAssembly: globalType("WebAssembly"),
      WebGLRenderingContext: globalType("WebGLRenderingContext"),
      userAgentData: typeof navigator !== "undefined" ? typeof navigator.userAgentData : "undefined",
      permissions: typeof navigator !== "undefined" ? typeof navigator.permissions : "undefined",
      serviceWorker: typeof navigator !== "undefined" ? typeof navigator.serviceWorker : "undefined",
      clipboard: typeof navigator !== "undefined" ? typeof navigator.clipboard : "undefined",
      gpu: typeof navigator !== "undefined" ? typeof navigator.gpu : "undefined",
      cookieStore: globalType("cookieStore"),
    },
    descriptors: {
      navigator_webdriver: typeof navigator !== "undefined" ? descriptorShape(navigator, "webdriver") : null,
      navigator_userAgent: typeof navigator !== "undefined" ? descriptorShape(navigator, "userAgent") : null,
      navigator_languages: typeof navigator !== "undefined" ? descriptorShape(navigator, "languages") : null,
      navigator_platform: typeof navigator !== "undefined" ? descriptorShape(navigator, "platform") : null,
      navigator_hardwareConcurrency:
        typeof navigator !== "undefined" ? descriptorShape(navigator, "hardwareConcurrency") : null,
      navigator_deviceMemory: typeof navigator !== "undefined" ? descriptorShape(navigator, "deviceMemory") : null,
      crypto_getRandomValues: typeof crypto !== "undefined" ? descriptorShape(crypto, "getRandomValues") : null,
      crypto_randomUUID: typeof crypto !== "undefined" ? descriptorShape(crypto, "randomUUID") : null,
      performance_now: typeof performance !== "undefined" ? descriptorShape(performance, "now") : null,
    },
    functions,
    prototypes: {
      navigator: typeof navigator !== "undefined" ? protoKeys(navigator) : [],
      document: typeof document !== "undefined" ? protoKeys(document) : [],
      window: typeof window !== "undefined" ? protoKeys(window, 2) : [],
      performance: typeof performance !== "undefined" ? protoKeys(performance) : [],
      crypto: typeof crypto !== "undefined" ? protoKeys(crypto) : [],
    },
  };
}

function summarizeRuntimeProbe() {
  try {
    if (globalThis.__sdk_P) summarizeSdkState(globalThis.__sdk_P);
  } catch {}
  return {
    sdk_state: globalThis.__openReverseLabSdkStateSummary || null,
    random_stats: globalThis.__openReverseLabRandomStats || null,
    sdk_warmup: globalThis.__openReverseLabSdkWarmupSummary || null,
    public_token_calls: Array.isArray(globalThis.__openReverseLabSdkPublicTokenCalls)
      ? globalThis.__openReverseLabSdkPublicTokenCalls.slice(-20)
      : [],
    config_probes: Array.isArray(globalThis.__openReverseLabSdkConfigProbes)
      ? globalThis.__openReverseLabSdkConfigProbes.slice(-20)
      : [],
    lenient_function_get_mode: globalThis.__openReverseLabLenientFunctionGetMode || "bind",
    lenient_function_stats: globalThis.__openReverseLabLenientFunctionStats || null,
    first_requirements_idle_replay: globalThis.__openReverseLabFirstRequirementsIdleReplay || null,
    key_hint_stats: globalThis.__openReverseLabKeyHintStats || null,
    feature_shape: summarizeFeatureShape(),
    phase_random_trace: Array.isArray(globalThis.__openReverseLabSdkPhaseRandomTrace)
      ? globalThis.__openReverseLabSdkPhaseRandomTrace.slice(-20)
      : [],
    turnstile_vm_preflight: globalThis.__openReverseLabTurnstileVmPreflight || null,
    turnstile_vm_execution_trace: globalThis.__openReverseLabTurnstileVmExecutionTrace || null,
    performance_now_stats: globalThis.__openReverseLabPerformanceNowStats || null,
    performance_now_trace_head: Array.isArray(globalThis.__openReverseLabPerformanceNowTrace)
      ? globalThis.__openReverseLabPerformanceNowTrace.slice(0, 40).map(compactPerformanceNowTraceEntry)
      : [],
    performance_now_trace: Array.isArray(globalThis.__openReverseLabPerformanceNowTrace)
      ? globalThis.__openReverseLabPerformanceNowTrace.slice(-80).map(compactPerformanceNowTraceEntry)
      : [],
    answer_loop_stats: globalThis.__openReverseLabAnswerLoopStats || null,
    answer_loop_trace: Array.isArray(globalThis.__openReverseLabAnswerLoopTrace)
      ? globalThis.__openReverseLabAnswerLoopTrace.slice(-80).map(compactAnswerLoopTraceEntry)
      : [],
    public_token_candidate_scan: globalThis.__openReverseLabPublicTokenCandidateScan || null,
    random_trace_head: Array.isArray(globalThis.__openReverseLabRandomTraceHead)
      ? globalThis.__openReverseLabRandomTraceHead.slice(0, 40)
      : [],
    random_trace: Array.isArray(globalThis.__openReverseLabRandomTrace)
      ? globalThis.__openReverseLabRandomTrace.slice(-80)
      : [],
  };
}

function runPublicTokenCandidateScan(internal, resp, options = {}) {
  const P = internal && internal.P;
  const targets = Array.isArray(options.targets) ? options.targets : [];
  if (!P || typeof P._runCheck !== "function" || !targets.length) return null;
  const maxAttemptDefault = Math.max(0, Math.floor(Number(options.max_attempt || 0)));
  const maxElapsedDefault = Math.max(0, Math.floor(Number(options.max_elapsed || 0)));
  const probes = Array.isArray(options.config_source_replay_probes)
    ? options.config_source_replay_probes
    : [];
  const out = {
    enabled: true,
    target_count: targets.length,
    max_attempt_default: maxAttemptDefault,
    max_elapsed_default: maxElapsedDefault,
    targets: [],
    raw_values_printed: false,
  };
  for (const target of targets) {
    if (!target || typeof target !== "object") continue;
    const label = typeof target.label === "string" ? target.label : "target";
    const probeIndex = Math.max(0, Math.floor(Number(target.probe_index || 0)));
    const probe = probes[probeIndex] && typeof probes[probeIndex] === "object" ? probes[probeIndex] : {};
    const rawEntries = Array.isArray(probe.result_entries_raw) ? probe.result_entries_raw : [];
    const configValues = configValuesFromRawEntries(rawEntries);
    const maxAttempt = Math.max(0, Math.floor(Number(target.max_attempt ?? maxAttemptDefault)));
    const maxElapsed = Math.max(0, Math.floor(Number(target.max_elapsed ?? maxElapsedDefault)));
    const targetLength = Math.max(0, Math.floor(Number(target.length || 0)));
    const targetHash = typeof target.sha256_prefix === "string" ? target.sha256_prefix : "";
    const prefix = typeof target.prefix === "string" ? target.prefix : "";
    let seed = null;
    let difficulty = null;
    if (target.kind === "requirements") {
      seed = P.requirementsSeed;
      difficulty = "0";
    } else if (target.kind === "enforcement") {
      const pow = resp && resp.proofofwork && typeof resp.proofofwork === "object" ? resp.proofofwork : {};
      seed = pow.seed;
      difficulty = pow.difficulty;
    }
    const result = {
      label,
      kind: target.kind,
      probe_index: probeIndex,
      raw_entry_count: rawEntries.length,
      config_value_count: configValues.count,
      config_array_length: configValues.values.length,
      max_attempt: maxAttempt,
      max_elapsed: maxElapsed,
      target_length: targetLength,
      target_sha256_prefix: targetHash,
      seed_shape: primitiveShape(seed),
      difficulty_shape: primitiveShape(difficulty),
      success_count: 0,
      matches: [],
    };
    if (!configValues.count || typeof seed !== "string" || typeof difficulty !== "string" || !prefix || !targetHash) {
      result.skipped = true;
      out.targets.push(result);
      continue;
    }
    const now = typeof performance !== "undefined" && performance.now ? performance.now() : Date.now();
    for (let attempt = 0; attempt <= maxAttempt; attempt++) {
      for (let elapsed = 0; elapsed <= maxElapsed; elapsed++) {
        const config = configValues.values.slice();
        let answer = null;
        try {
          answer = P._runCheck(now - elapsed, seed, difficulty, config, attempt);
        } catch {
          answer = null;
        }
        if (typeof answer !== "string" || !answer) continue;
        result.success_count++;
        const token = prefix + answer;
        const tokenHash = sha256PrefixString(token);
        if (token.length === targetLength && tokenHash === targetHash) {
          result.matches.push({
            attempt,
            elapsed,
            length: token.length,
            sha256_prefix: tokenHash,
          });
          if (result.matches.length >= 20) break;
        }
      }
      if (result.matches.length >= 20) break;
    }
    out.targets.push(result);
  }
  globalThis.__openReverseLabPublicTokenCandidateScan = out;
  return out;
}

async function runSdkWarmup(mode, internal, resp, key, options = {}) {
  if (!mode || mode === "none") return;
  const steps = [];
  const P = internal.P;
  const publicTokenCalls = Array.isArray(globalThis.__openReverseLabSdkPublicTokenCalls)
    ? globalThis.__openReverseLabSdkPublicTokenCalls
    : [];
  globalThis.__openReverseLabSdkPublicTokenCalls = publicTokenCalls;
  const answerLoopProbeInstalled = installAnswerLoopProbe(P);
  const performanceSkipBeforeWarmup = Math.max(
    0,
    Math.floor(Number(options.performance_now_skip_before_warmup || 0))
  );
  const performanceSkipBeforeEnforcementWarmup = Math.max(
    0,
    Math.floor(Number(options.performance_now_skip_before_enforcement_warmup || 0))
  );
  const soCollectorOverlapBeforeEnforcementWarmup =
    options.so_collector_overlap_before_enforcement_warmup === true;
  let soCollectorOverlapSummary = { enabled: soCollectorOverlapBeforeEnforcementWarmup, started: false };
  const requirementsRandomNoiseAfterResult = Math.max(
    0,
    Math.floor(Number(options.requirements_random_noise_after_result || 0))
  );
  const enforcementRandomNoiseAfterResult = Math.max(
    0,
    Math.floor(Number(options.enforcement_random_noise_after_result || 0))
  );
  function randomNoiseAfterResultForLabel(label) {
    if (label === "getRequirementsToken") return requirementsRandomNoiseAfterResult;
    if (label === "getEnforcementToken") return enforcementRandomNoiseAfterResult;
    return 0;
  }
  if (
    performanceSkipBeforeWarmup > 0 &&
    typeof globalThis.__openReverseLabSkipPerformanceNowValues === "function"
  ) {
    globalThis.__openReverseLabSkipPerformanceNowValues(performanceSkipBeforeWarmup);
  }

  async function runPublicTokenCall(name, fn) {
    const beforePerformanceCursor = performanceNowTraceCursor();
    const beforeAnswerLoopCursor = answerLoopTraceCursor();
    const previousPerformanceLabel = globalThis.__openReverseLabActivePerformanceLabel;
    let idleReplayActive = false;
    try {
      globalThis.__openReverseLabActivePerformanceLabel = name;
      const startMs = typeof performance !== "undefined" && performance.now ? performance.now() : Date.now();
      const beforeRandomCursor = randomTraceCursor();
      const beforeSdkState = summarizeSdkState(P);
      const beforeTimeShape = timeShape();
      const idleReplay = globalThis.__openReverseLabFirstRequirementsIdleReplay;
      idleReplayActive =
        name === "getRequirementsToken" &&
        idleReplay &&
        idleReplay.applied !== true &&
        typeof idleReplay.burn_count === "number" &&
        idleReplay.burn_count > 0;
      if (idleReplayActive) idleReplay.active = true;
      try {
        const value = await fn();
        const randomNoiseAfterResult = randomNoiseAfterResultForLabel(name);
        let randomNoiseApplied = 0;
        for (let i = 0; i < randomNoiseAfterResult; i++) {
          Math.random();
          randomNoiseApplied++;
        }
        if (idleReplayActive) idleReplay.active = false;
        const afterSdkState = summarizeSdkState(P);
        const afterTimeShape = timeShape();
        const endMs = typeof performance !== "undefined" && performance.now ? performance.now() : Date.now();
        const result = summarizeVmResult(value);
        const phaseRandomTrace = recordPhaseRandomTrace(name, beforeRandomCursor, {
          before_sdk_state: beforeSdkState,
          after_sdk_state: afterSdkState,
          before_time_shape: beforeTimeShape,
          after_time_shape: afterTimeShape,
          result,
        });
        const performanceNowTrace = performanceNowTraceWindowSummary(name, beforePerformanceCursor);
        const answerLoopTrace = answerLoopTraceWindowSummary(name, beforeAnswerLoopCursor);
        const call = {
          name,
          async: true,
          elapsed_ms: Math.round(Math.max(0, endMs - startMs) * 1000) / 1000,
          result,
          before_sdk_state: beforeSdkState,
          after_sdk_state: afterSdkState,
          before_time_shape: beforeTimeShape,
          after_time_shape: afterTimeShape,
          phase_random_trace: phaseRandomTrace,
          performance_now_trace: performanceNowTrace,
          answer_loop_trace: answerLoopTrace,
          random_noise_after_result: {
            burn_count: randomNoiseAfterResult,
            burns_applied: randomNoiseApplied,
          },
        };
        publicTokenCalls.push(call);
        if (publicTokenCalls.length > 20) publicTokenCalls.splice(0, publicTokenCalls.length - 20);
        return call;
      } catch (error) {
        if (idleReplayActive) idleReplay.active = false;
        const afterSdkState = summarizeSdkState(P);
        const afterTimeShape = timeShape();
        const endMs = typeof performance !== "undefined" && performance.now ? performance.now() : Date.now();
        const phaseRandomTrace = recordPhaseRandomTrace(name, beforeRandomCursor, {
          before_sdk_state: beforeSdkState,
          after_sdk_state: afterSdkState,
          before_time_shape: beforeTimeShape,
          after_time_shape: afterTimeShape,
          error_type: error && error.name ? String(error.name) : "Error",
        });
        const performanceNowTrace = performanceNowTraceWindowSummary(name, beforePerformanceCursor);
        const answerLoopTrace = answerLoopTraceWindowSummary(name, beforeAnswerLoopCursor);
        const call = {
          name,
          async: true,
          elapsed_ms: Math.round(Math.max(0, endMs - startMs) * 1000) / 1000,
          error_type: error && error.name ? String(error.name) : "Error",
          before_sdk_state: beforeSdkState,
          after_sdk_state: afterSdkState,
          before_time_shape: beforeTimeShape,
          after_time_shape: afterTimeShape,
          phase_random_trace: phaseRandomTrace,
          performance_now_trace: performanceNowTrace,
          answer_loop_trace: answerLoopTrace,
        };
        publicTokenCalls.push(call);
        if (publicTokenCalls.length > 20) publicTokenCalls.splice(0, publicTokenCalls.length - 20);
        throw error;
      }
    } finally {
      try {
        globalThis.__openReverseLabActivePerformanceLabel = previousPerformanceLabel;
      } catch {}
    }
  }

  try {
    if (
      (mode === "requirements" || mode === "public-token-sequence" || mode === "public-token-live-sequence") &&
      P?.getRequirementsToken
    ) {
      const call = await runPublicTokenCall("getRequirementsToken", () => P.getRequirementsToken());
      steps.push({ name: call.name, result: call.result });
    }
    if (mode === "public-token-live-sequence" && P?.getRequirementsToken) {
      const call = await runPublicTokenCall("getRequirementsToken", () => P.getRequirementsToken());
      steps.push({ name: call.name, result: call.result });
    }
    if (
      (mode === "enforcement" || mode === "public-token-sequence" || mode === "public-token-live-sequence") &&
      P?.getEnforcementToken
    ) {
      const enforcementSkip = Math.max(
        0,
        Math.floor(Number(options.math_random_skip_before_enforcement_warmup || 0))
      );
      if (enforcementSkip > 0 && typeof globalThis.__openReverseLabSkipMathRandomValues === "function") {
        globalThis.__openReverseLabSkipMathRandomValues(enforcementSkip);
      }
      if (
        performanceSkipBeforeEnforcementWarmup > 0 &&
        typeof globalThis.__openReverseLabSkipPerformanceNowValues === "function"
      ) {
        globalThis.__openReverseLabSkipPerformanceNowValues(performanceSkipBeforeEnforcementWarmup);
      }
      internal.D(resp, key);
      let soCollectorOverlapPromise = null;
      const call = await runPublicTokenCall("getEnforcementToken", () => {
        if (
          soCollectorOverlapBeforeEnforcementWarmup &&
          resp &&
          resp.so &&
          typeof resp.so.collector_dx === "string" &&
          typeof internal.jt === "function"
        ) {
          try {
            soCollectorOverlapSummary.started = true;
            soCollectorOverlapPromise = internal.jt(resp.so.collector_dx, key);
          } catch (error) {
            soCollectorOverlapSummary.error_type = error && error.name ? String(error.name) : "Error";
          }
        }
        return P.getEnforcementToken(resp);
      });
      if (soCollectorOverlapPromise && typeof soCollectorOverlapPromise.then === "function") {
        try {
          const overlapValue = await soCollectorOverlapPromise;
          soCollectorOverlapSummary.result = summarizeVmResult(overlapValue);
        } catch (error) {
          soCollectorOverlapSummary.error_type = error && error.name ? String(error.name) : "Error";
        }
      }
      steps.push({ name: call.name, result: call.result });
    }
    globalThis.__openReverseLabSdkWarmupSummary = {
      mode,
      steps,
      answer_loop_probe_installed: answerLoopProbeInstalled,
      request_idle_time_remaining_ms: globalThis.__openReverseLabRequestIdleTimeRemainingMs,
      performance_now_skip_before_warmup: performanceSkipBeforeWarmup,
      performance_now_skip_before_enforcement_warmup: performanceSkipBeforeEnforcementWarmup,
      so_collector_overlap_before_enforcement_warmup: soCollectorOverlapSummary,
      requirements_random_noise_after_result: requirementsRandomNoiseAfterResult,
      enforcement_random_noise_after_result: enforcementRandomNoiseAfterResult,
      math_random_skip_before_enforcement_warmup: Math.max(
        0,
        Math.floor(Number(options.math_random_skip_before_enforcement_warmup || 0))
      ),
      state_after: summarizeSdkState(P),
    };
  } catch (error) {
    globalThis.__openReverseLabSdkWarmupSummary = {
      mode,
      steps,
      answer_loop_probe_installed: answerLoopProbeInstalled,
      request_idle_time_remaining_ms: globalThis.__openReverseLabRequestIdleTimeRemainingMs,
      performance_now_skip_before_warmup: performanceSkipBeforeWarmup,
      performance_now_skip_before_enforcement_warmup: performanceSkipBeforeEnforcementWarmup,
      so_collector_overlap_before_enforcement_warmup: soCollectorOverlapSummary,
      requirements_random_noise_after_result: requirementsRandomNoiseAfterResult,
      enforcement_random_noise_after_result: enforcementRandomNoiseAfterResult,
      math_random_skip_before_enforcement_warmup: Math.max(
        0,
        Math.floor(Number(options.math_random_skip_before_enforcement_warmup || 0))
      ),
      state_after: summarizeSdkState(P),
      error: String(error),
    };
  }
}

async function runInstrumentedN(resp, dx, options = {}) {
  const beforeRandomCursor = randomTraceCursor();
  const beforeSdkState = summarizeSdkState(globalThis.__sdk_P);
  const beforeTimeShape = timeShape();
  const beforeSoGlobals = summarizeSoGlobals();
  const turnstileVmPreflight = summarizeTurnstileVmPreflight(resp, dx, globalThis.__sdk_internal);
  globalThis.__openReverseLabTurnstileVmPreflight = turnstileVmPreflight;
  const executionTraceController = installTurnstileVmExecutionTrace(
    options.turnstile_vm_execution_trace === true,
    {
      map_value_replay: options.map_value_replay || null,
      window_property_access_trace: options.window_property_access_trace === true,
    }
  );
  globalThis.__openReverseLabTurnstileVmExecutionTrace = executionTraceController.trace;
  // Activate Map value replay during _n VM execution
  if (options.map_value_replay) {
    defineHiddenGlobal("__openReverseLabMapValueReplayActive", true);
  }
  if (options.window_property_access_trace) {
    defineHiddenGlobal("__openReverseLabWindowPropertyAccessTraceEnabled", true);
  }
  try {
    const value = await globalThis.__sdk_gen_t(resp, dx);
    defineHiddenGlobal("__openReverseLabMapValueReplayActive", false);
    defineHiddenGlobal("__openReverseLabWindowPropertyAccessTraceEnabled", false);
    executionTraceController.restore();
    const afterSdkState = summarizeSdkState(globalThis.__sdk_P);
    const afterTimeShape = timeShape();
    const afterSoGlobals = summarizeSoGlobals();
    recordPhaseRandomTrace("_n", beforeRandomCursor, {
      before_sdk_state: beforeSdkState,
      after_sdk_state: afterSdkState,
      before_time_shape: beforeTimeShape,
      after_time_shape: afterTimeShape,
      so_globals_before: beforeSoGlobals,
      so_globals_after: afterSoGlobals,
      turnstile_vm_preflight: turnstileVmPreflight,
      turnstile_vm_execution_trace: executionTraceController.trace,
      turnstile_vm_completion: {
        completed: true,
        error_type: null,
        result: summarizeVmResult(value),
      },
      result: summarizeVmResult(value),
    });
    return value;
  } catch (error) {
    defineHiddenGlobal("__openReverseLabMapValueReplayActive", false);
    defineHiddenGlobal("__openReverseLabWindowPropertyAccessTraceEnabled", false);
    executionTraceController.restore();
    const afterSdkState = summarizeSdkState(globalThis.__sdk_P);
    const afterTimeShape = timeShape();
    const afterSoGlobals = summarizeSoGlobals();
    recordPhaseRandomTrace("_n", beforeRandomCursor, {
      before_sdk_state: beforeSdkState,
      after_sdk_state: afterSdkState,
      before_time_shape: beforeTimeShape,
      after_time_shape: afterTimeShape,
      so_globals_before: beforeSoGlobals,
      so_globals_after: afterSoGlobals,
      turnstile_vm_preflight: turnstileVmPreflight,
      turnstile_vm_execution_trace: executionTraceController.trace,
      turnstile_vm_completion: {
        completed: false,
        error_type: error && error.name ? String(error.name) : "Error",
      },
      error_type: error && error.name ? String(error.name) : "Error",
    });
    throw error;
  }
}

function fixedTimeFromInput(input) {
  const env = input.environment_snapshot || input.browser_env || {};
  return (
    (typeof input.fixed_time_ms === "number" ? input.fixed_time_ms : null) ||
    Date.parse(env.captured_at || env.date_string || "") ||
    Date.now()
  );
}

function buildSyntheticSoState(flowStartTsMs, nowMs) {
  const now = nowMs || Date.now();
  const elapsed = Math.max(45000, Math.min(90000, now - (flowStartTsMs || now - 60000)));
  const firstSpan = Math.max(12000, elapsed - 4500);
  const pointerSamples = 99;
  const clickSamples = 5;
  const wheelSamples = 11;
  const x = 1199.33;
  const y = 452.0;
  return {
    __oai_so_bc: 0,
    __oai_so_bm: 0,
    __oai_so_cn: pointerSamples,
    __oai_so_cs: 2058,
    __oai_so_cs2: 317960,
    __oai_so_fn: 1,
    __oai_so_fs: firstSpan,
    __oai_so_fs2: firstSpan * firstSpan,
    __oai_so_hc: 0,
    __oai_so_ht: 0,
    __oai_so_i: pointerSamples + 12,
    __oai_so_k: 0,
    __oai_so_kp: 0,
    __oai_so_lx: x,
    __oai_so_ly: y,
    __oai_so_m: 61753,
    __oai_so_p: 0,
    __oai_so_pc: 0,
    __oai_so_s: elapsed,
    __oai_so_sn: pointerSamples,
    __oai_so_sp: 0,
    __oai_so_spt: 1,
    __oai_so_ss: 63709.1,
    __oai_so_ss2: 77403400.0,
    __oai_so_st: clickSamples,
    __oai_so_sw: wheelSamples,
    __oai_so_sx0: x,
    __oai_so_sy0: y,
    __oai_so_t0: flowStartTsMs || now - elapsed,
    __oai_so_wb: 0,
    __oai_so_we: 0,
    __oai_so_wl: null,
  };
}

async function main() {
  const input = JSON.parse(await readStdin());
  const fixedNow = fixedTimeFromInput(input);
  if (!input.so_state) {
    input.so_state = buildSyntheticSoState(input.flow_start_ts_ms, fixedNow);
  } else if (input.so_state_merge_defaults) {
    const merged = buildSyntheticSoState(input.flow_start_ts_ms, fixedNow);
    for (const [key, value] of Object.entries(input.so_state)) {
      if (value !== null && value !== undefined) merged[key] = value;
    }
    input.so_state = merged;
  }
  setupMock(input);

  const sdkSrc = patchSdk(await readSdkSource(input), input.vm_timeout_ms || 800);
  vm.runInThisContext(sdkSrc, { filename: "sentinel_sdk.js" });

  const resp = input.sentinel_resp;
  const key = input.key;
  const internal = globalThis.__sdk_internal;
  if (!internal) throw new Error("SDK internals were not exposed");
  if (input.emit_config_probes === true || Array.isArray(input.config_source_replay_probes)) {
    installConfigProbe(internal.P, {
      entry_indices: input.config_probe_entry_indices,
      replay_probes: input.config_source_replay_probes,
    });
  }
  const sdkStateOverrideSummary = applySdkStateOverrides(input.sdk_state_overrides);
  if (input.public_token_candidate_scan && typeof input.public_token_candidate_scan === "object") {
    runPublicTokenCandidateScan(internal, resp, {
      ...input.public_token_candidate_scan,
      config_source_replay_probes: input.config_source_replay_probes,
    });
  }
  if (input.math_random_skip_before_warmup) {
    globalThis.__openReverseLabSkipMathRandomValues(input.math_random_skip_before_warmup);
  }
  await runSdkWarmup(input.sdk_warmup_mode || "none", internal, resp, key, {
    math_random_skip_before_enforcement_warmup: input.math_random_skip_before_enforcement_warmup,
    performance_now_skip_before_warmup: input.performance_now_skip_before_warmup,
    performance_now_skip_before_enforcement_warmup: input.performance_now_skip_before_enforcement_warmup,
    so_collector_overlap_before_enforcement_warmup: input.so_collector_overlap_before_enforcement_warmup === true,
    requirements_random_noise_after_result: input.requirements_random_noise_after_result,
    enforcement_random_noise_after_result: input.enforcement_random_noise_after_result,
  });

  let result;
  if (input.mode === "enforcement_t") {
    internal.D(resp, key);
    if (input.run_so_sequence_before_t && resp.so) {
      if (resp.so.collector_dx) {
        await internal.jt(resp.so.collector_dx, key);
      }
      if (resp.so.snapshot_dx) {
        await internal.jt(resp.so.snapshot_dx, key);
      }
      if (resp.so.collector_dx) {
        await internal.jt(resp.so.collector_dx, key);
      }
    }
    if (input.math_random_skip_before_t) {
      globalThis.__openReverseLabSkipMathRandomValues(input.math_random_skip_before_t);
    }
    const turnstileLenientModeInput = String(input.turnstile_lenient_function_get_mode || "");
    const turnstileLenientMode =
      turnstileLenientModeInput === "unbound" || turnstileLenientModeInput === "undefined"
        ? turnstileLenientModeInput
        : null;
    const priorLenientMode = globalThis.__openReverseLabLenientFunctionGetMode || "bind";
    try {
      if (turnstileLenientMode) {
        defineHiddenGlobal("__openReverseLabLenientFunctionGetMode", turnstileLenientMode);
      }
      result = await runInstrumentedN(resp, resp.turnstile.dx, {
        turnstile_vm_execution_trace: input.turnstile_vm_execution_trace === true,
        map_value_replay: input.map_value_replay || null,
        window_property_access_trace: input.window_property_access_trace === true,
      });
    } finally {
      if (turnstileLenientMode) {
        defineHiddenGlobal("__openReverseLabLenientFunctionGetMode", priorLenientMode);
      }
    }
  } else if (input.mode === "token_bundle") {
    // Mirror the public SDK lifecycle in one process so the collector and
    // snapshot share the same session-observer VM state:
    // challenge binding -> collector -> turnstile -> observer snapshot.
    let collectorRan = false;
    let tValue = "";
    let soValue = "";
    internal.D(resp, key);

    if (resp.so && resp.so.collector_dx) {
      await internal.jt(resp.so.collector_dx, key);
      collectorRan = true;
    }

    if (resp.turnstile && resp.turnstile.dx) {
      tValue = await runInstrumentedN(resp, resp.turnstile.dx, {
        turnstile_vm_execution_trace: input.turnstile_vm_execution_trace === true,
        map_value_replay: input.map_value_replay || null,
        window_property_access_trace: input.window_property_access_trace === true,
      });
    }

    // collector_dx initializes the globals.  The HTTP protocol has no DOM
    // event loop, so restore its task-scoped observer sample before snapshot.
    if (input.restore_so_state_after_collector && input.so_state) {
      for (const [stateKey, stateValue] of Object.entries(input.so_state)) {
        defineGlobal(stateKey, stateValue);
      }
    }

    if (resp.so && resp.so.snapshot_dx) {
      soValue = collectorRan
        ? await internal.Nt(resp.so.snapshot_dx)
        : await internal.jt(resp.so.snapshot_dx, key);
    }

    process.stdout.write(
      JSON.stringify({
        ok: true,
        result: {
          t: typeof tValue === "string" ? tValue : "",
          so: typeof soValue === "string" ? soValue : "",
          collector_ran: collectorRan,
        },
      })
    );
    return;
  } else if (input.mode === "so" || input.mode === "so_snapshot") {
    if (input.run_collector_before_so && resp.so && resp.so.collector_dx) {
      await internal.jt(resp.so.collector_dx, key);
    }
    result = await internal.jt(resp.so.snapshot_dx, key);
  } else if (input.mode === "so_collector") {
    result = await internal.jt(resp.so.collector_dx, key);
  } else if (input.mode === "live_sequence_summary") {
    internal.D(resp, key);
    const before = summarizeSoGlobals();
    const collector1 = await internal.jt(resp.so.collector_dx, key);
    const afterCollector1 = summarizeSoGlobals();
    const so = await internal.jt(resp.so.snapshot_dx, key);
    const afterSnapshot = summarizeSoGlobals();
    const collector2 = await internal.jt(resp.so.collector_dx, key);
    const afterCollector2 = summarizeSoGlobals();
    const t = await runInstrumentedN(resp, resp.turnstile.dx, {
      turnstile_vm_execution_trace: input.turnstile_vm_execution_trace === true,
      map_value_replay: input.map_value_replay || null,
      window_property_access_trace: input.window_property_access_trace === true,
    });
    process.stdout.write(
      JSON.stringify({
        ok: true,
        result: {
          collector1: summarizeVmResult(collector1),
          so: summarizeVmResult(so),
          collector2: summarizeVmResult(collector2),
          t: summarizeVmResult(t),
          runtime: summarizeRuntimeProbe(),
          states: {
            before,
            after_collector1: afterCollector1,
            after_snapshot: afterSnapshot,
            after_collector2: afterCollector2,
          },
        },
      })
    );
    return;
  } else {
    throw new Error(`unknown mode: ${input.mode}`);
  }

  process.stdout.write(
    JSON.stringify({
      ok: true,
      result,
      probe: input.emit_probe_summary ? summarizeRuntimeProbe() : undefined,
      sdk_state_overrides: input.emit_probe_summary ? sdkStateOverrideSummary : undefined,
    })
  );
}

main().catch((err) => {
  process.stdout.write(JSON.stringify({ ok: false, error: String(err && err.stack || err) }));
  process.exitCode = 1;
});
