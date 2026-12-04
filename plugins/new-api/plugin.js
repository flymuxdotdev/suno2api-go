// Suno2API /v0/ Task Plugin for New API
// Contract: https://github.com/flymuxdotdev/suno2api-go (api/suno/v0/gateway.proto)

const MODEL_ENDPOINTS = {
  generate: true,
  cover: true,
  extend: true,
  infill: true,
  mashup: true,
  add_vocals: true,
  add_instrumental: true,
};

const TWO_CLIP_OPERATIONS = {
  generate: true,
  cover: true,
  extend: true,
  infill: true,
  mashup: true,
  add_vocals: true,
  add_instrumental: true,
  sounds: true,
  speech: true,
};

const SYNC_OPERATIONS = {
  lyrics: true,
  upsample_style: true,
  download_mp3: true,
  download_wav: true,
  voice_phrase: true,
  voice_verification: true,
  voice_verification_get: true,
  voice_create: true,
  voice_get: true,
};

const FREE_OPERATIONS = {
  voice_phrase: true,
  voice_verification_get: true,
  voice_get: true,
  file_create: true,
};

const FILE_TASK_PREFIX = "file:";

const MAX_CLIP_COUNT = 128;

export const meta = {
  apiVersion: 1,
  key: "suno2api",
  name: "Suno2API",
  icon: "text:S2",
  description: {
    en: "Suno2API /v0/ music, stems, MIDI, speech and sound generation",
    zh: "Suno2API /v0/ 音乐、分轨、MIDI、语音与音效生成",
  },
  version: "1.2.0",
  author: { name: "suno2api-go" },
  models: ["v6", "v6-mini", "v6-wild", "chirp-v5", "chirp-v4-5", "chirp-v4", "chirp-v3-5"],
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  usageSchema: {
    // Number of generated audio clips or billable operations.
    clips: {
      type: "number",
      unit: "count",
      unitLabel: { en: "clip", zh: "首" },
      description: { en: "Audio generation unit price", zh: "音频生成单价" },
    },
    // Suno /v0/ operation category.
    operation: {
      enum: [
        "generate",
        "cover",
        "extend",
        "full_song",
        "infill",
        "mashup",
        "add_vocals",
        "add_instrumental",
        "stems_two",
        "stems_twelve",
        "stems_extract",
        "midi",
        "sounds",
        "speech",
        "voice_recording",
        "voice_from_audio",
        "upload",
        "midi_upload",
        "lyrics",
        "upsample_style",
        "download_mp3",
        "download_wav",
        "voice_phrase",
        "voice_verification",
        "voice_verification_get",
        "voice_create",
        "voice_get",
        "file_create",
      ],
      enumLabels: {
        generate: { en: "Generate music", zh: "生成音乐" },
        cover: { en: "Cover audio", zh: "翻唱音频" },
        extend: { en: "Extend audio", zh: "续写音频" },
        full_song: { en: "Join full song", zh: "拼接完整歌曲" },
        infill: { en: "Infill section", zh: "局部重绘" },
        mashup: { en: "Mashup audio", zh: "混音合成" },
        add_vocals: { en: "Add vocals", zh: "添加人声" },
        add_instrumental: { en: "Add instrumental", zh: "添加伴奏" },
        stems_two: { en: "Split two stems", zh: "二轨分轨" },
        stems_twelve: { en: "Split twelve stems", zh: "十二轨分轨" },
        stems_extract: { en: "Extract single stem", zh: "单轨提取" },
        midi: { en: "Transcribe MIDI", zh: "转 MIDI" },
        sounds: { en: "Generate sound effects", zh: "生成音效" },
        speech: { en: "Generate speech", zh: "生成语音" },
        voice_recording: { en: "Extract voice recording", zh: "提取音色录音" },
        voice_from_audio: { en: "Create voice from audio", zh: "从歌曲创建音色" },
        upload: { en: "Upload audio", zh: "上传音频" },
        midi_upload: { en: "Upload MIDI", zh: "上传 MIDI" },
        lyrics: { en: "Generate lyrics", zh: "生成歌词" },
        upsample_style: { en: "Upsample style tags", zh: "润色风格标签" },
        download_mp3: { en: "Download MP3", zh: "下载 MP3" },
        download_wav: { en: "Download WAV", zh: "下载无损 WAV" },
        voice_phrase: { en: "Get voice verification phrase", zh: "获取音色验证短语" },
        voice_verification: { en: "Verify voice", zh: "验证音色" },
        voice_verification_get: { en: "Get voice verification status", zh: "查询音色验证状态" },
        voice_create: { en: "Create voice", zh: "创建音色" },
        voice_get: { en: "Get voice", zh: "查询音色" },
        file_create: { en: "Store a file", zh: "存储文件" },
      },
      description: { en: "Suno operation type", zh: "Suno 操作类型" },
    },
    // Whether Suno Max Mode is enabled (doubles upstream credit cost).
    max_mode: {
      type: "boolean",
      description: { en: "Whether Max Mode is enabled", zh: "是否启用 Max Mode" },
    },
  },
  protocols: [{ name: "openai_responses", supports: ["stream", "sync", "background"] }],
  routes: [
    // Async generation routes (return task_id, poll GET /v0/tasks/:id)
    { method: "POST", path: "/v0/audio", type: "submit", action: "generate", decode: "decodeAudio", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/covers", type: "submit", action: "cover", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/extensions", type: "submit", action: "extend", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/full-song", type: "submit", action: "full_song", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/infill", type: "submit", action: "infill", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/mashups", type: "submit", action: "mashup", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/vocals", type: "submit", action: "add_vocals", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/instrumental", type: "submit", action: "add_instrumental", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/stems", type: "submit", action: "stems", decode: "decodeStems", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/:id/midi", type: "submit", action: "midi", decode: "decodeClipOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/sounds", type: "submit", action: "sounds", decode: "decodeSounds", render: "renderSubmit" },
    { method: "POST", path: "/v0/speech", type: "submit", action: "speech", decode: "decodeSpeech", render: "renderSubmit" },
    { method: "POST", path: "/v0/voices/recordings", type: "submit", action: "voice_recording", decode: "decodeFileOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/voices/from-audio", type: "submit", action: "voice_from_audio", decode: "decodeVoiceFromAudio", render: "renderSubmit" },
    { method: "POST", path: "/v0/audio/uploads", type: "submit", action: "upload", decode: "decodeFileOperation", render: "renderSubmit" },
    { method: "POST", path: "/v0/midi/uploads", type: "submit", action: "midi_upload", decode: "decodeFileOperation", render: "renderSubmit" },

    // Task & file query routes
    { method: "GET", path: "/v0/tasks/:id", type: "query", taskIdParam: "id", render: "renderTask" },
    { method: "GET", path: "/v0/files/:id", type: "query", taskIdParam: "id", render: "renderTask" },

    // File storage route (multipart completes immediately; a file_url download
    // is tracked asynchronously and polled via GET /v0/files/:id or /v0/tasks/:id)
    { method: "POST", path: "/v0/files", type: "submit", action: "file_create", decode: "decodeFileCreate", render: "renderFileCreate" },

    // Synchronous direct-return routes (immediate completion, retainResult: false)
    { method: "POST", path: "/v0/lyrics", type: "submit", action: "lyrics", decode: "decodeSyncOperation", render: "renderSync", retainResult: false },
    { method: "POST", path: "/v0/styles/upsample", type: "submit", action: "upsample_style", decode: "decodeSyncOperation", render: "renderSync", retainResult: false },
    { method: "POST", path: "/v0/audio/:id/download", type: "submit", action: "download", decode: "decodeDownload", render: "renderSync", retainResult: false },
    { method: "GET", path: "/v0/voices/phrase", type: "submit", action: "voice_phrase", decode: "decodeVoicePhrase", render: "renderSync", retainResult: false },
    { method: "POST", path: "/v0/voices/verifications", type: "submit", action: "voice_verification", decode: "decodeSyncOperation", render: "renderSync", retainResult: false },
    { method: "GET", path: "/v0/voices/verifications/:id", type: "submit", action: "voice_verification_get", decode: "decodeVoiceVerificationGet", render: "renderSync", retainResult: false },
    { method: "POST", path: "/v0/voices", type: "submit", action: "voice_create", decode: "decodeSyncOperation", render: "renderSync", retainResult: false },
    { method: "GET", path: "/v0/voices/:id", type: "submit", action: "voice_get", decode: "decodeVoiceGet", render: "renderSync", retainResult: false },
  ],
};

function trimmed(value) {
  return String(value === undefined || value === null ? "" : value).trim();
}

function isPlainObject(value) {
  return Boolean(value && typeof value === "object" && !Array.isArray(value));
}

function requireJsonObject(ctx) {
  if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
  if (!isPlainObject(ctx.body.value)) throw new Error("request body must be a JSON object");
  return Object.assign({}, ctx.body.value);
}

function rejectUnsupportedDurationFlags(body) {
  if (Object.prototype.hasOwnProperty.call(body, "duration_guidance") && body.duration_guidance !== undefined) {
    throw new Error("duration_guidance is not supported by this gateway");
  }
  if (Object.prototype.hasOwnProperty.call(body, "duration_strict") && body.duration_strict !== undefined) {
    throw new Error("duration_strict is not supported by this gateway");
  }
}

function requireClipId(ctx) {
  const id = trimmed((ctx.params || {}).id);
  if (!id) throw new Error("audio id path parameter is required");
  return id;
}

function resolveModel(body, fallback) {
  return trimmed(body.model) || fallback;
}

function upstreamPrefix(ctx) {
  return ctx && ctx.upstream && ctx.upstream.kind === "new_api" ? "/suno2api" : "";
}

function stripInternalFields(req) {
  const out = {};
  for (const key of Object.keys(req || {})) {
    if (
      key === "_clipId" ||
      key === "_fileId" ||
      key === "_multipart" ||
      key === "_modelExplicit" ||
      key === "_verificationId" ||
      key === "_voiceId" ||
      key === "_voiceRecordingId" ||
      key === "_language"
    ) {
      continue;
    }
    if (req[key] !== undefined) out[key] = req[key];
  }
  return out;
}

function queryParam(ctx, name) {
  const query = ctx && ctx.query;
  if (isPlainObject(query) && query[name] !== undefined) {
    const val = query[name];
    if (Array.isArray(val)) return val.length > 0 ? trimmed(val[0]) : "";
    return trimmed(val);
  }
  let raw = trimmed(ctx && ctx.rawQuery);
  if (!raw) {
    const rawPath = trimmed((ctx && ctx.url) || (ctx && ctx.path));
    const idx = rawPath.indexOf("?");
    if (idx >= 0) raw = rawPath.slice(idx + 1);
  }
  if (!raw) return "";
  for (const part of raw.split("&")) {
    if (!part) continue;
    const eq = part.indexOf("=");
    const k = eq >= 0 ? part.slice(0, eq) : part;
    const v = eq >= 0 ? part.slice(eq + 1) : "";
    let decodedKey = k;
    try {
      decodedKey = decodeURIComponent(k.replace(/\+/g, " "));
    } catch (_) {}
    if (decodedKey === name) {
      try {
        return trimmed(decodeURIComponent(v.replace(/\+/g, " ")));
      } catch (_) {
        return trimmed(v);
      }
    }
  }
  return "";
}

function coerceBooleanField(obj, key) {
  if (!Object.prototype.hasOwnProperty.call(obj, key) || obj[key] === undefined) return;
  const val = obj[key];
  if (typeof val === "boolean") return;
  if (typeof val === "string") {
    const lower = trimmed(val).toLowerCase();
    if (lower === "true") {
      obj[key] = true;
      return;
    }
    if (lower === "false") {
      obj[key] = false;
      return;
    }
  }
  throw new Error(key + " must be a boolean");
}

function coerceNumberField(obj, key, integerOnly) {
  if (!Object.prototype.hasOwnProperty.call(obj, key) || obj[key] === undefined || obj[key] === null) return;
  const val = obj[key];
  if (typeof val === "string" && trimmed(val) === "") {
    // An empty metadata value means "not set", never 0.
    delete obj[key];
    return;
  }
  const n = typeof val === "number" ? val : typeof val === "string" ? Number(trimmed(val)) : NaN;
  if (!Number.isFinite(n) || (integerOnly && !Number.isInteger(n))) {
    throw new Error(key + (integerOnly ? " must be an integer" : " must be a number"));
  }
  obj[key] = n;
}

// OpenAI Responses API defines metadata as map<string, string>, so typed
// gateway fields arrive as strings ("true", "120", JSON objects) from standard
// SDKs and must be coerced before forwarding to protojson /v0/audio.
function normalizeResponsesMetadata(meta) {
  const out = Object.assign({}, meta || {});
  coerceBooleanField(out, "instrumental");
  coerceBooleanField(out, "max_mode");
  coerceBooleanField(out, "duration_guidance");
  coerceBooleanField(out, "duration_strict");
  coerceNumberField(out, "duration", true);
  if (typeof out.controls === "string" && trimmed(out.controls)) {
    try {
      const parsed = JSON.parse(out.controls);
      if (!isPlainObject(parsed)) throw new Error("controls must be a JSON object");
      out.controls = parsed;
    } catch (e) {
      throw new Error("controls must be a valid JSON object");
    }
  }
  if (isPlainObject(out.controls)) {
    const controls = Object.assign({}, out.controls);
    coerceNumberField(controls, "audio_influence", false);
    coerceNumberField(controls, "style_influence", false);
    coerceNumberField(controls, "weirdness", false);
    coerceNumberField(controls, "variety", true);
    out.controls = controls;
  }
  return out;
}

function validateAudioBody(body) {
  rejectUnsupportedDurationFlags(body);
  const hasDesc = Boolean(trimmed(body.description));
  const hasLyrics = Boolean(trimmed(body.lyrics));
  const hasStyle = Boolean(trimmed(body.style));
  const hasNegStyle = Boolean(trimmed(body.negative_style));
  if (hasDesc && (hasStyle || hasNegStyle)) {
    throw new Error("description cannot be combined with style or negative_style");
  }
  if (hasDesc && hasLyrics && body.instrumental !== true) {
    throw new Error("description cannot be combined with lyrics");
  }
  if (hasNegStyle && !hasStyle) {
    throw new Error("negative_style is only valid alongside style");
  }
}

function validateSpeechBody(body) {
  rejectUnsupportedDurationFlags(body);
  const hasScript = Boolean(trimmed(body.script));
  const hasPrompt = Boolean(trimmed(body.prompt));
  if (hasScript === hasPrompt) {
    throw new Error("exactly one of script or prompt is required");
  }
  if (!hasScript && (trimmed(body.style) || trimmed(body.negative_style))) {
    throw new Error("style and negative_style are only valid with script");
  }
}

function validateOperationBody(action, body) {
  if (action === "generate") {
    validateAudioBody(body);
    return;
  }
  if (action === "speech") {
    validateSpeechBody(body);
    return;
  }
  if (action === "sounds") {
    if (!trimmed(body.description)) throw new Error("description is required");
    return;
  }
  if (action === "extend") {
    const continueAt = Number(body.continue_at);
    if (body.continue_at === undefined || body.continue_at === null || !Number.isFinite(continueAt) || continueAt < 0) {
      throw new Error("continue_at must be a non-negative number");
    }
    return;
  }
  if (action === "infill") {
    const startS = Number(body.start_s);
    const endS = Number(body.end_s);
    if (body.start_s === undefined || body.end_s === undefined || !Number.isFinite(startS) || !Number.isFinite(endS) || startS < 0 || endS <= startS) {
      throw new Error("start_s (>= 0) and end_s (> start_s) are required");
    }
    return;
  }
  if (action === "mashup") {
    if (!trimmed(body.additional_audio_id)) throw new Error("additional_audio_id is required");
    return;
  }
  if (action === "stems_two" || action === "stems_twelve" || action === "stems_extract") {
    if (action === "stems_extract" && !trimmed(body.stem_name)) {
      throw new Error("stem_name is required when mode is extract");
    }
    return;
  }
  if (action === "voice_from_audio") {
    if (!trimmed(body.audio_id)) throw new Error("audio_id is required");
    if (!trimmed(body.name)) throw new Error("name is required");
    return;
  }
  if (action === "upload" || action === "midi_upload") {
    if (!trimmed(body.file_id)) throw new Error("file_id is required");
    return;
  }
  if (action === "voice_recording") {
    if (!trimmed(body.file_id)) throw new Error("file_id is required");
    const recType = trimmed(body.recording_type) || "source";
    if (recType !== "source" && recType !== "verification") {
      throw new Error("recording_type must be source or verification");
    }
    return;
  }
  if (action === "file_create") {
    const link = trimmed(body.file_url);
    if (!link) throw new Error('file_url is required; send a file as the multipart part "file" instead');
    if (!/^https?:\/\//i.test(link)) throw new Error("file_url must be an http or https link");
    return;
  }
  if (action === "upsample_style") {
    if (!trimmed(body.style)) throw new Error("style is required");
    return;
  }
  if (action === "voice_verification") {
    if (!trimmed(body.voice_recording_id) || !trimmed(body.verification_recording_id) || !trimmed(body.phrase_id)) {
      throw new Error("voice_recording_id, verification_recording_id and phrase_id are required");
    }
    return;
  }
  if (action === "voice_create") {
    if (!trimmed(body.voice_recording_id) || !trimmed(body.verification_id) || !trimmed(body.name)) {
      throw new Error("voice_recording_id, verification_id and name are required");
    }
  }
}

function routePathForAction(action, clipId) {
  const encodedId = clipId ? encodeURIComponent(clipId) : "";
  switch (action) {
    case "generate":
      return "/v0/audio";
    case "cover":
      return "/v0/audio/" + encodedId + "/covers";
    case "extend":
      return "/v0/audio/" + encodedId + "/extensions";
    case "full_song":
      return "/v0/audio/" + encodedId + "/full-song";
    case "infill":
      return "/v0/audio/" + encodedId + "/infill";
    case "mashup":
      return "/v0/audio/" + encodedId + "/mashups";
    case "add_vocals":
      return "/v0/audio/" + encodedId + "/vocals";
    case "add_instrumental":
      return "/v0/audio/" + encodedId + "/instrumental";
    case "stems_two":
    case "stems_twelve":
    case "stems_extract":
      return "/v0/audio/" + encodedId + "/stems";
    case "midi":
      return "/v0/audio/" + encodedId + "/midi";
    case "sounds":
      return "/v0/sounds";
    case "speech":
      return "/v0/speech";
    case "voice_recording":
      return "/v0/voices/recordings";
    case "voice_from_audio":
      return "/v0/voices/from-audio";
    case "upload":
      return "/v0/audio/uploads";
    case "midi_upload":
      return "/v0/midi/uploads";
    case "file_create":
      return "/v0/files";
    case "lyrics":
      return "/v0/lyrics";
    case "upsample_style":
      return "/v0/styles/upsample";
    case "download_mp3":
    case "download_wav":
      return "/v0/audio/" + encodedId + "/download";
    case "voice_phrase":
      return "/v0/voices/phrase";
    case "voice_verification":
      return "/v0/voices/verifications";
    case "voice_verification_get":
      return "/v0/voices/verifications/" + encodedId;
    case "voice_create":
      return "/v0/voices";
    case "voice_get":
      return "/v0/voices/" + encodedId;
    default:
      throw new Error("unsupported operation: " + action);
  }
}

function operationFromContext(ctx) {
  const action = trimmed(ctx && ctx.action);
  if (action) return action;
  return "generate";
}

function countCompletedClips(body) {
  if (!isPlainObject(body) || !Array.isArray(body.clips)) return 0;
  let count = 0;
  for (const clip of body.clips) {
    if (isPlainObject(clip) && trimmed(clip.status).toLowerCase() === "complete") {
      count++;
    }
  }
  return Math.min(count, MAX_CLIP_COUNT);
}

function mapFileStatus(status) {
  switch (trimmed(status).toLowerCase()) {
    case "processing":
      return { status: "IN_PROGRESS", progress: "50%" };
    case "ready":
      return { status: "SUCCESS", progress: "100%" };
    case "error":
      return { status: "FAILURE", progress: "100%" };
    default:
      return { status: "UNKNOWN", progress: "" };
  }
}

function mapV0Status(status) {
  switch (trimmed(status).toLowerCase()) {
    case "submitted":
      return { status: "IN_PROGRESS", progress: "10%" };
    case "queued":
      return { status: "IN_PROGRESS", progress: "30%" };
    case "streaming":
      return { status: "IN_PROGRESS", progress: "70%" };
    case "complete":
      return { status: "SUCCESS", progress: "100%" };
    case "error":
      return { status: "FAILURE", progress: "100%" };
    default:
      return { status: "UNKNOWN", progress: "" };
  }
}

function artifactKey(prefix, id) {
  return prefix + "-" + utils.hmacSHA256(String(id), "new-api:suno2api:artifact-key");
}

function extractArtifacts(data) {
  const list = [];
  if (!isPlainObject(data)) return list;

  if (Array.isArray(data.clips)) {
    for (const clip of data.clips) {
      if (!isPlainObject(clip) || !trimmed(clip.id)) continue;
      const audioUrl = trimmed(clip.audio_url);
      if (audioUrl) {
        list.push({ key: artifactKey("audio", clip.id), type: "audio", mimeType: "audio/mpeg", url: audioUrl });
      }
      const coverUrl = trimmed(clip.cover_image_large_url) || trimmed(clip.cover_image_url);
      if (coverUrl) {
        list.push({ key: artifactKey("cover", clip.id), type: "image", url: coverUrl });
      }
    }
  }

  if (isPlainObject(data.stems) && Array.isArray(data.stems.stems)) {
    for (let i = 0; i < data.stems.stems.length; i++) {
      const stem = data.stems.stems[i];
      if (!isPlainObject(stem)) continue;
      const stemUrl = trimmed(stem.audio_url);
      if (!stemUrl) continue;
      const stemId = trimmed(stem.audio_id) || (trimmed(stem.name) + "-" + String(stem.take || i));
      list.push({ key: artifactKey("stem", stemId), type: "audio", mimeType: "audio/mpeg", url: stemUrl });
    }
  }

  if (isPlainObject(data.midi) && trimmed(data.midi.url)) {
    const midiId = trimmed(data.id) || "midi";
    list.push({ key: artifactKey("midi", midiId), type: "file", mimeType: "audio/midi", url: trimmed(data.midi.url) });
  }

  return list;
}

function escapedAttribute(value) {
  return trimmed(value).replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

function responsesText(req) {
  const texts = [];
  const input = req.input;
  if (typeof input === "string") texts.push(input);
  else if (Array.isArray(input)) {
    for (const item of input) {
      if (typeof item === "string") {
        texts.push(item);
        continue;
      }
      if (!isPlainObject(item)) continue;
      const content = item.content === undefined ? [item] : Array.isArray(item.content) ? item.content : [item.content];
      for (const part of content) {
        if (typeof part === "string") {
          texts.push(part);
          continue;
        }
        if (!isPlainObject(part)) continue;
        if (["input_text", "text"].includes(part.type) && typeof part.text === "string") texts.push(part.text);
      }
    }
  }
  return texts
    .filter(function (text) {
      return trimmed(text);
    })
    .join("\n");
}

function responseContent(ctx, task) {
  const data = isPlainObject(task && task.data) ? task.data : {};
  const clips = Array.isArray(data.clips) ? data.clips : [];
  const lyricsParts = [];
  for (const clip of clips) {
    if (!isPlainObject(clip)) continue;
    const title = trimmed(clip.title);
    const metaObj = isPlainObject(clip.metadata) ? clip.metadata : {};
    const lyrics = trimmed(metaObj.lyrics);
    if (lyrics) {
      lyricsParts.push(title ? title + "\n" + lyrics : lyrics);
    } else if (title) {
      lyricsParts.push(title);
    }
  }
  const content = [
    {
      type: "output_text",
      text: lyricsParts.join("\n\n") || "Music generation completed.",
      annotations: [],
      logprobs: [],
    },
  ];
  for (const clip of clips) {
    if (!isPlainObject(clip) || !trimmed(clip.id) || !trimmed(clip.audio_url)) continue;
    const key = artifactKey("audio", clip.id);
    const artifact = ctx && ctx.artifacts && ctx.artifacts[key];
    const url = trimmed(artifact && artifact.url);
    if (!url) throw new Error("audio artifact is unavailable");
    content.push({
      type: "output_text",
      text: '<audio controls src="' + escapedAttribute(url) + '"></audio>',
      annotations: [],
      logprobs: [],
    });
  }
  return content;
}

function responseText(ctx, task) {
  return responseContent(ctx, task)
    .map(function (part) {
      return part.text;
    })
    .join("\n\n");
}

export function buildSubmitRequest(ctx) {
  const action = operationFromContext(ctx);
  const req = isPlainObject(ctx.requestBody) ? ctx.requestBody : {};
  const headers = { Authorization: "Bearer " + ctx.apiKey };

  if (action === "voice_phrase") {
    const recId = trimmed(req._voiceRecordingId || req.voice_recording_id);
    if (!recId) throw new Error("voice_recording_id query parameter is required");
    const params = ["voice_recording_id=" + encodeURIComponent(recId)];
    const lang = trimmed(req._language || req.language);
    if (lang) params.push("language=" + encodeURIComponent(lang));
    const url = ctx.baseUrl + upstreamPrefix(ctx) + "/v0/voices/phrase?" + params.join("&");
    return { url: url, method: "GET", headers: headers, action: action };
  }

  if (action === "voice_verification_get") {
    const verificationId = trimmed(req._verificationId);
    if (!verificationId) throw new Error("verification id path parameter is required");
    const url = ctx.baseUrl + upstreamPrefix(ctx) + routePathForAction(action, verificationId);
    return { url: url, method: "GET", headers: headers, action: action };
  }

  if (action === "voice_get") {
    const voiceId = trimmed(req._voiceId);
    if (!voiceId) throw new Error("voice id path parameter is required");
    const url = ctx.baseUrl + upstreamPrefix(ctx) + routePathForAction(action, voiceId);
    return { url: url, method: "GET", headers: headers, action: action };
  }

  const clipId = trimmed(req._clipId);
  const path = routePathForAction(action, clipId);
  const url = ctx.baseUrl + upstreamPrefix(ctx) + path;

  if (action === "file_create" && req._multipart === true) {
    const files = Array.isArray(ctx.files) ? ctx.files : [];
    const filePart = files.find(function (f) {
      return f && f.field === "file";
    });
    if (!filePart) throw new Error("file multipart part is required");
    const parts = [{ name: "file", fileRef: filePart.ref, filename: filePart.filename || "file" }];
    return { url: url, method: "POST", headers: headers, bodyType: "multipart", parts: parts, action: action };
  }

  const payload = stripInternalFields(req);
  validateOperationBody(action, payload);
  if (MODEL_ENDPOINTS[action]) {
    const upstreamModel = trimmed(ctx.upstreamModel);
    if (upstreamModel && (req._modelExplicit || upstreamModel !== trimmed(ctx.model))) {
      payload.model = upstreamModel;
    }
  }
  headers["Content-Type"] = "application/json";
  return { url: url, method: "POST", headers: headers, body: payload, action: action };
}

export function parseSubmitResponse(ctx, resp) {
  const action = operationFromContext(ctx);
  const body = resp && isPlainObject(resp.body) ? resp.body : {};
  const req = isPlainObject(ctx.requestBody) ? ctx.requestBody : {};
  const state = { operation: action, max_mode: req.max_mode === true };

  if (action === "file_create") {
    const publicId = trimmed(ctx.publicTaskId);
    if (!publicId) throw new Error("missing gateway task id");
    const fileStatus = trimmed(body.status).toLowerCase();
    if (fileStatus === "ready") {
      return {
        taskId: publicId,
        taskData: body,
        immediate: { status: "SUCCESS", progress: "100%" },
        state: state,
      };
    }
    if (fileStatus === "error") {
      return {
        taskId: publicId,
        taskData: body,
        immediate: { status: "FAILURE", progress: "100%", reason: trimmed(body.error) || "file failed" },
        state: state,
      };
    }
    const isCascadedNewAPI = Boolean(ctx && ctx.upstream && ctx.upstream.kind === "new_api");
    const upstreamFileId = isCascadedNewAPI ? trimmed(body.task_id) || trimmed(body.id) : trimmed(body.id);
    if (!upstreamFileId) throw new Error("file id is empty");
    return {
      taskId: FILE_TASK_PREFIX + upstreamFileId,
      taskData: body,
      state: state,
    };
  }

  if (SYNC_OPERATIONS[action]) {
    const publicId = trimmed(ctx.publicTaskId);
    if (!publicId) throw new Error("missing gateway task id");
    return {
      taskId: publicId,
      taskData: body,
      immediate: {
        status: "SUCCESS",
        progress: "100%",
        url: trimmed(body.url),
      },
      state: state,
    };
  }

  const taskId = trimmed(body.task_id);
  if (!taskId) throw new Error("task_id is empty");
  return {
    taskId: taskId,
    taskData: {
      task_id: taskId,
      status: trimmed(body.status) || "submitted",
      created_at: trimmed(body.created_at),
    },
    state: state,
  };
}

export function buildQueryRequest(ctx) {
  const rawTaskId = trimmed(ctx && ctx.taskId);
  if (rawTaskId.startsWith(FILE_TASK_PREFIX)) {
    const fileId = rawTaskId.slice(FILE_TASK_PREFIX.length);
    return {
      url: ctx.baseUrl + upstreamPrefix(ctx) + "/v0/files/" + encodeURIComponent(fileId),
      method: "GET",
      headers: { Authorization: "Bearer " + ctx.apiKey },
    };
  }
  return {
    url: ctx.baseUrl + upstreamPrefix(ctx) + "/v0/tasks/" + encodeURIComponent(rawTaskId),
    method: "GET",
    headers: { Authorization: "Bearer " + ctx.apiKey },
  };
}

export function parseTaskResult(ctx, body) {
  if (!isPlainObject(body)) return { status: "UNKNOWN" };
  const rawTaskId = trimmed(ctx && ctx.taskId);
  if (rawTaskId.startsWith(FILE_TASK_PREFIX)) {
    const mapped = mapFileStatus(body.status);
    return {
      taskId: rawTaskId,
      status: mapped.status,
      progress: mapped.progress,
      reason: mapped.status === "FAILURE" ? trimmed(body.error) || "file failed" : "",
      data: body,
    };
  }
  const mapped = mapV0Status(body.status);
  const result = {
    taskId: trimmed(body.id) || ctx.taskId,
    status: mapped.status,
    progress: mapped.progress,
    reason: mapped.status === "FAILURE" ? trimmed(body.error) || "task failed" : "",
    data: body,
  };
  if (mapped.status === "SUCCESS") {
    const artifacts = extractArtifacts(body);
    if (artifacts.length > 0) result.url = artifacts[0].url;
  }
  return result;
}

export function extractUsage(ctx) {
  if (ctx.usagePurpose === "billing_ratios") return null;
  const action = operationFromContext(ctx);
  const req = isPlainObject(ctx.requestBody) ? ctx.requestBody : {};
  const maxMode = req.max_mode === true;

  if (FREE_OPERATIONS[action]) {
    return { clips: 0, operation: action, max_mode: false };
  }
  if (action === "download_mp3" || action === "download_wav") {
    return { clips: req.confirm === true ? 1 : 0, operation: action, max_mode: false };
  }
  if (TWO_CLIP_OPERATIONS[action]) {
    return { clips: 2, operation: action, max_mode: maxMode };
  }
  return { clips: 1, operation: action, max_mode: false };
}

export function extractUsageOnComplete(task, taskResult, body) {
  const state = isPlainObject(task && task.state) ? task.state : {};
  const operation = trimmed(state.operation) || trimmed(task && task.action) || "generate";
  const maxMode = state.max_mode === true;

  if (FREE_OPERATIONS[operation]) {
    return { clips: 0, operation: operation, max_mode: false };
  }

  if (operation === "download_mp3" || operation === "download_wav") {
    const ok = isPlainObject(body) && trimmed(body.status).toLowerCase() === "ok";
    return { clips: ok ? 1 : 0, operation: operation, max_mode: false };
  }

  if (TWO_CLIP_OPERATIONS[operation]) {
    return { clips: countCompletedClips(body), operation: operation, max_mode: maxMode };
  }

  return { clips: 1, operation: operation, max_mode: false };
}

export function listArtifacts(task) {
  if (!task || task.status !== "SUCCESS") return [];
  return extractArtifacts(task.data).map(function (item) {
    const out = { key: item.key, type: item.type };
    if (item.mimeType) out.mimeType = item.mimeType;
    return out;
  });
}

export function buildContentRequest(ctx) {
  const artifacts = extractArtifacts(ctx && ctx.data);
  const match = artifacts.find(function (item) {
    return item.key === ctx.artifactKey;
  });
  if (!match || !match.url) throw new Error("artifact_not_found");
  return { url: match.url, method: ctx.clientRequest.method, credentialless: true };
}

export const protocols = {
  openai_responses: {
    decodeRequest: function (ctx) {
      if (!ctx.body || ctx.body.kind !== "json") throw new Error("JSON body required");
      const req = ctx.body.value;
      if (!isPlainObject(req)) throw new Error("request body must be an object");
      if (req.input !== undefined && typeof req.input !== "string" && !Array.isArray(req.input)) {
        throw new Error("input must be a string or array");
      }
      if (req.metadata !== undefined && !isPlainObject(req.metadata)) {
        throw new Error("metadata must be an object");
      }
      const input = responsesText(req);
      const requestBody = normalizeResponsesMetadata(req.metadata);
      const promptText = input || trimmed(req.prompt);
      const hasCustom = Boolean(trimmed(requestBody.lyrics) || trimmed(requestBody.style));
      if (!trimmed(requestBody.description) && !hasCustom && promptText) {
        requestBody.description = promptText;
      }
      if (!trimmed(requestBody.description) && !hasCustom && requestBody.instrumental !== true) {
        throw new Error("input is required");
      }
      validateAudioBody(requestBody);
      requestBody._modelExplicit = true;
      return { kind: "submit", model: ctx.model, action: "generate", requestBody: requestBody };
    },
    renderEvents: function (ctx, task, previousState) {
      const status = String((task && task.status) || "UNKNOWN").toUpperCase();
      const value = Number(String((task && task.progress) || "").replace("%", ""));
      const progress = Number.isFinite(value) && value >= 0 && value <= 100 ? value : null;
      const state = { status: status, progress: progress };
      if (status === "SUCCESS") {
        const text = responseText(ctx, task);
        const events = previousState && previousState.status === status ? [] : [{ type: "output", data: text }];
        return { events: events, state: state, done: true };
      }
      if (status === "FAILURE") {
        return { events: [{ type: "error", code: "task_failed", message: (task && task.fail_reason) || "task failed" }], state: state, done: true };
      }
      if (previousState && previousState.status === status && previousState.progress === progress) {
        return { events: [], state: state, done: false };
      }
      const event = { type: "progress", message: status.toLowerCase() };
      if (progress !== null) event.progress = progress;
      return { events: [event], state: state, done: false };
    },
    renderFinal: function (ctx, task) {
      return {
        output: [{ type: "message", status: "completed", role: "assistant", content: responseContent(ctx, task) }],
        metadata: { vendor: "suno2api" },
      };
    },
  },
};

function decodeActionFromPath(ctx) {
  const path = trimmed(ctx && ctx.path);
  if (path.endsWith("/covers")) return "cover";
  if (path.endsWith("/extensions")) return "extend";
  if (path.endsWith("/full-song")) return "full_song";
  if (path.endsWith("/infill")) return "infill";
  if (path.endsWith("/mashups")) return "mashup";
  if (path.endsWith("/vocals")) return "add_vocals";
  if (path.endsWith("/instrumental")) return "add_instrumental";
  if (path.endsWith("/midi")) return "midi";
  if (path.endsWith("/lyrics")) return "lyrics";
  if (path.endsWith("/styles/upsample")) return "upsample_style";
  if (path.endsWith("/voices/verifications")) return "voice_verification";
  if (path.endsWith("/voices")) return "voice_create";
  return "generate";
}

function fileActionFromPath(ctx) {
  const path = trimmed(ctx && ctx.path);
  if (path.endsWith("/audio/uploads")) return "upload";
  if (path.endsWith("/midi/uploads")) return "midi_upload";
  if (path.endsWith("/voices/recordings")) return "voice_recording";
  throw new Error("unsupported file operation path: " + path);
}

export const native = {
  decodeAudio: function (ctx) {
    const body = requireJsonObject(ctx);
    validateAudioBody(body);
    const explicitModel = Boolean(trimmed(body.model));
    const model = resolveModel(body, "v6");
    body._modelExplicit = explicitModel;
    return { kind: "submit", model: model, action: "generate", requestBody: body };
  },
  decodeClipOperation: function (ctx) {
    const body = requireJsonObject(ctx);
    const clipId = requireClipId(ctx);
    const action = decodeActionFromPath(ctx);
    validateOperationBody(action, body);
    const explicitModel = Boolean(trimmed(body.model));
    const model = MODEL_ENDPOINTS[action] ? resolveModel(body, "v6") : "v6";
    body._clipId = clipId;
    body._modelExplicit = explicitModel;
    return { kind: "submit", model: model, action: action, requestBody: body };
  },
  decodeStems: function (ctx) {
    const body = requireJsonObject(ctx);
    const clipId = requireClipId(ctx);
    const mode = trimmed(body.mode).toLowerCase();
    if (mode !== "two" && mode !== "twelve" && mode !== "extract") {
      throw new Error("mode must be one of two, twelve, or extract");
    }
    const action = "stems_" + mode;
    validateOperationBody(action, body);
    body._clipId = clipId;
    return { kind: "submit", model: "v6", action: action, requestBody: body };
  },
  decodeSounds: function (ctx) {
    const body = requireJsonObject(ctx);
    validateOperationBody("sounds", body);
    return { kind: "submit", model: "v6", action: "sounds", requestBody: body };
  },
  decodeSpeech: function (ctx) {
    const body = requireJsonObject(ctx);
    validateSpeechBody(body);
    return { kind: "submit", model: "v6-mini", action: "speech", requestBody: body };
  },
  decodeFileOperation: function (ctx) {
    const body = requireJsonObject(ctx);
    const action = fileActionFromPath(ctx);
    validateOperationBody(action, body);
    return { kind: "submit", model: "v6", action: action, requestBody: body };
  },
  decodeVoiceFromAudio: function (ctx) {
    const body = requireJsonObject(ctx);
    validateOperationBody("voice_from_audio", body);
    return { kind: "submit", model: "v6", action: "voice_from_audio", requestBody: body };
  },
  decodeFileCreate: function (ctx) {
    if (ctx.body && ctx.body.kind === "multipart") {
      const files = Array.isArray(ctx.body.files) ? ctx.body.files : [];
      const hasFile = files.some(function (f) {
        return f && f.field === "file";
      });
      if (!hasFile) throw new Error("file part is required");
      return { kind: "submit", model: "v6", action: "file_create", requestBody: { _multipart: true } };
    }
    const body = requireJsonObject(ctx);
    validateOperationBody("file_create", body);
    return { kind: "submit", model: "v6", action: "file_create", requestBody: body };
  },
  decodeDownload: function (ctx) {
    const body = requireJsonObject(ctx);
    const clipId = requireClipId(ctx);
    const format = trimmed(body.format).toLowerCase() || "mp3";
    if (format !== "mp3" && format !== "wav") {
      throw new Error("format must be mp3 or wav");
    }
    const action = format === "wav" ? "download_wav" : "download_mp3";
    body._clipId = clipId;
    return { kind: "submit", model: "v6", action: action, requestBody: body };
  },
  decodeSyncOperation: function (ctx) {
    const body = requireJsonObject(ctx);
    const action = decodeActionFromPath(ctx);
    validateOperationBody(action, body);
    return { kind: "submit", model: "v6", action: action, requestBody: body };
  },
  decodeVoicePhrase: function (ctx) {
    const recId = queryParam(ctx, "voice_recording_id");
    if (!recId) throw new Error("voice_recording_id query parameter is required");
    const requestBody = { _voiceRecordingId: recId };
    const lang = queryParam(ctx, "language");
    if (lang) requestBody._language = lang;
    return { kind: "submit", model: "v6", action: "voice_phrase", requestBody: requestBody };
  },
  decodeVoiceVerificationGet: function (ctx) {
    const id = trimmed((ctx.params || {}).id);
    if (!id) throw new Error("verification id path parameter is required");
    return { kind: "submit", model: "v6", action: "voice_verification_get", requestBody: { _verificationId: id } };
  },
  decodeVoiceGet: function (ctx) {
    const id = trimmed((ctx.params || {}).id);
    if (!id) throw new Error("voice id path parameter is required");
    return { kind: "submit", model: "v6", action: "voice_get", requestBody: { _voiceId: id } };
  },
  renderSubmit: function (ctx, task) {
    const data = isPlainObject(task && task.data) ? task.data : {};
    return {
      task_id: String((task && task.task_id) || ""),
      status: trimmed(data.status) || "submitted",
      created_at: trimmed(data.created_at),
    };
  },
  renderTask: function (ctx, task) {
    const data = isPlainObject(task && task.data) ? task.data : {};
    const failed = String((task && task.status) || "").toUpperCase() === "FAILURE";
    if (trimmed(data.id)) {
      if (failed && trimmed(data.status).toLowerCase() !== "error") {
        // New API failed the task itself (timeout, polling errors) after the
        // last answer it kept: report the failure, not that stale answer.
        return Object.assign({}, data, {
          status: "error",
          error: trimmed(task && task.fail_reason) || trimmed(data.error) || "task failed",
        });
      }
      return data;
    }
    const statusMap = {
      NOT_START: "submitted",
      SUBMITTED: "submitted",
      QUEUED: "queued",
      IN_PROGRESS: "streaming",
      SUCCESS: "complete",
      FAILURE: "error",
    };
    const status = statusMap[String((task && task.status) || "").toUpperCase()] || "submitted";
    return {
      id: String((task && task.task_id) || ""),
      status: status,
      operation: "",
      created_at: trimmed(data.created_at),
      error: status === "error" ? trimmed(task && task.fail_reason) || "task failed" : null,
      clips: [],
    };
  },
  renderFileCreate: function (ctx, task) {
    const data = isPlainObject(task && task.data) ? Object.assign({}, task.data) : {};
    const taskId = trimmed(task && task.task_id);
    if (taskId) {
      data.task_id = taskId;
    }
    return data;
  },
  renderSync: function (ctx, task) {
    return isPlainObject(task && task.data) ? task.data : {};
  },
  error: function (ctx, error) {
    return {
      error: String((error && error.message) || "request failed"),
      code: String((error && error.code) || "invalid_request"),
    };
  },
};
