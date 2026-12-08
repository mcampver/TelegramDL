<script setup>
// Vista de YouTube: pegar un enlace, ver las calidades y encolar la descarga,
// entera o dividida en partes por tiempo. Las descargas encoladas aparecen en
// la vista Descargas como cualquier otra (pausa, reintento, borrado).
//
// Llamadas: dentro de la ventana nativa se usan los bindings de Wails
// (window.go.main.App.YouTube*); en navegador o acceso remoto, /api/youtube/*.
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  AlertCircle,
  ArrowUpRight,
  CheckCircle2,
  Download,
  Folder,
  Info,
  Music,
  RefreshCw,
  ScrollText,
  Search,
  Video
} from '../icons'
import { useI18n } from '../i18n'
import { isWailsRuntime, useAuthToken } from '../composables/useAuthToken'
import AppButton from '../components/AppButton.vue'

const { t, has } = useI18n()
const { authHeaders } = useAuthToken()

const props = defineProps({
  settings: { type: Object, required: true },
  // Lista de descargas de App.vue, solo lectura: el panel de actividad
  // elige de aquí qué tarea de YouTube mostrar.
  downloads: { type: Array, default: () => [] },
  active: { type: Boolean, default: false },
  notify: { type: Function, default: () => {} }
})

// El navegador de cookies vive en el `settings` de App.vue: se lee de ahí y
// se cambia emitiendo el parche y el guardado, igual que hace SettingsView.
const emit = defineEmits(['update:settings', 'save-settings'])

// Debe coincidir con config.YouTubeCookieBrowsers (pkg/config).
const COOKIE_BROWSERS = [
  'firefox',
  'chrome',
  'edge',
  'brave',
  'chromium',
  'opera',
  'vivaldi'
]
const cookieBrowserLabel = (b) => b.charAt(0).toUpperCase() + b.slice(1)

const setCookiesBrowser = (value) => {
  emit('update:settings', { youtube_cookies_browser: value })
  emit('save-settings')
}

// Debe coincidir con youtube.MinPartSizeMB, youtube.MinPartSeconds y
// youtube.MaxParts en pkg/youtube: el backend vuelve a validar y calcula las
// partes de verdad; esto es solo la vista previa.
const MIN_PART_MB = 10
const MIN_PART_SECONDS = 10
const MAX_PARTS = 200
const PART_PREF_KEY = 'tgdl_youtube_part'

const url = ref('')
const status = ref(null)
const info = ref(null)
const selected = ref('')
const split = ref(false)
const probing = ref(false)
const queueing = ref(false)
const installing = ref(false)
const error = ref('')

const readPartPref = () => {
  try {
    const saved = JSON.parse(localStorage.getItem(PART_PREF_KEY) || 'null')
    if (saved && Number(saved.value) > 0 && ['MB', 'GB'].includes(saved.unit))
      return saved
  } catch {
    /* sin almacenamiento: valores por defecto */
  }
  return { value: 2, unit: 'GB' }
}
const partPref = readPartPref()
const partValue = ref(partPref.value)
const partUnit = ref(partPref.unit)
watch([partValue, partUnit], ([value, unit]) => {
  try {
    localStorage.setItem(PART_PREF_KEY, JSON.stringify({ value, unit }))
  } catch {
    /* preferencia de comodidad: si no se guarda, no pasa nada */
  }
})

const nativeApp = () => (isWailsRuntime() ? window.go?.main?.App || null : null)

const api = async (path, options = {}) => {
  const response = await fetch(path, {
    ...options,
    headers: {
      'Content-Type': 'application/json',
      ...(options.headers || {}),
      ...authHeaders()
    }
  })
  const data = await response.json().catch(() => ({}))
  if (!response.ok)
    throw new Error(data.detail || data.error || t('common.serverError'))
  return data
}

// call usa el binding nativo si existe y, si no, la ruta REST equivalente.
const call = async (binding, args, path, body) => {
  const app = nativeApp()
  if (app?.[binding]) {
    try {
      return await app[binding](...args)
    } catch (err) {
      throw new Error(err?.message || String(err), { cause: err })
    }
  }
  return api(path, {
    method: body === undefined ? 'GET' : 'POST',
    body: body === undefined ? undefined : JSON.stringify(body)
  })
}

const loadStatus = async () => {
  try {
    status.value = await call('YouTubeStatus', [], '/api/youtube/status')
  } catch (err) {
    error.value = err.message
  }
}

// Se consulta al entrar en la vista: el usuario puede haber instalado
// ffmpeg o yt-dlp por su cuenta mientras tanto.
watch(
  () => props.active,
  (isActive) => {
    if (isActive) loadStatus()
  },
  { immediate: true }
)

const ready = computed(() => !!status.value?.ytdlp_path)
const hasFFmpeg = computed(() => !!status.value?.ffmpeg_path)

const install = async () => {
  installing.value = true
  error.value = ''
  try {
    status.value = await call('YouTubeInstall', [], '/api/youtube/install', {})
    props.notify(
      t('youtube.installed', { version: status.value?.ytdlp_version || '' })
    )
  } catch (err) {
    error.value = err.message
  } finally {
    installing.value = false
  }
}

const probe = async () => {
  const link = url.value.trim()
  if (!link) return
  probing.value = true
  error.value = ''
  info.value = null
  selected.value = ''
  try {
    const data = await call('YouTubeProbe', [link], '/api/youtube/probe', {
      url: link
    })
    info.value = data
    const first = (data.options || []).find((o) => usable(o))
    selected.value = first ? first.format_id : ''
  } catch (err) {
    error.value = err.message
  } finally {
    probing.value = false
  }
}

const usable = (opt) => hasFFmpeg.value || !opt.needs_merge

const selectedOption = computed(
  () =>
    (info.value?.options || []).find((o) => o.format_id === selected.value) ||
    null
)

const formatBytes = (bytes) => {
  if (!bytes || bytes <= 0) return ''
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let i = 0
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024
    i++
  }
  return `${value.toFixed(value >= 100 || i === 0 ? 0 : 1)} ${units[i]}`
}

const formatDuration = (seconds) => {
  const s = Math.max(0, Math.round(seconds || 0))
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  const sec = s % 60
  const pad = (n) => String(n).padStart(2, '0')
  return h > 0 ? `${h}:${pad(m)}:${pad(sec)}` : `${m}:${pad(sec)}`
}

const optionTitle = (opt) => {
  if (opt.audio_only)
    return `${t('youtube.audioOnly')} · ${opt.container.toUpperCase()}`
  const fps = opt.fps > 30 ? opt.fps : ''
  return `${opt.height}p${fps} · ${opt.container.toUpperCase()}`
}

const optionCodecs = (opt) =>
  [opt.vcodec, opt.acodec].filter(Boolean).join(' + ')

const optionSize = (opt) => {
  if (!opt.size) return t('youtube.unknownSize')
  const size = formatBytes(opt.size)
  return opt.size_approx ? t('youtube.approx', { size }) : size
}

const partSizeMB = computed(() => {
  const value = Number(partValue.value)
  if (!(value > 0)) return 0
  return Math.round(partUnit.value === 'GB' ? value * 1024 : value)
})

// Misma cuenta que youtube.PlanParts.
const plannedParts = computed(() => {
  const opt = selectedOption.value
  const duration = info.value?.duration || 0
  if (!opt || !opt.size || duration <= 0 || partSizeMB.value < MIN_PART_MB)
    return 0
  let count = Math.ceil(opt.size / (partSizeMB.value * 1024 * 1024))
  count = Math.min(count, Math.floor(duration / MIN_PART_SECONDS), MAX_PARTS)
  return Math.max(1, count)
})

const partsSummary = computed(() => {
  const n = plannedParts.value
  if (n <= 1) return ''
  return t('youtube.partsSummary', {
    n,
    size: formatBytes(selectedOption.value.size / n),
    duration: formatDuration(info.value.duration / n)
  })
})

const destination = computed(() => {
  const base = props.settings.download_folder || ''
  const sep = base.includes('\\') ? '\\' : '/'
  return base ? `${base.replace(/[\\/]+$/, '')}${sep}YouTube` : 'YouTube'
})

const canSplit = computed(
  () =>
    hasFFmpeg.value && !!selectedOption.value?.size && info.value?.duration > 0
)

const canDownload = computed(
  () =>
    ready.value &&
    !!selectedOption.value &&
    usable(selectedOption.value) &&
    !queueing.value &&
    (!split.value || partSizeMB.value >= MIN_PART_MB)
)

const download = async () => {
  if (!canDownload.value) return
  queueing.value = true
  error.value = ''
  const request = {
    url: url.value.trim(),
    format_id: selected.value,
    split: split.value && canSplit.value,
    part_size_mb: split.value ? partSizeMB.value : 0
  }
  try {
    const res = await call(
      'YouTubeDownload',
      [request],
      '/api/youtube/download',
      request
    )
    const title = info.value?.title || ''
    const msg =
      res.parts > 1
        ? t('youtube.queuedParts', { title, n: res.parts })
        : t('youtube.queued', { title })
    props.notify(`${msg} ${t('youtube.seeDownloads')}`)
  } catch (err) {
    error.value = err.message
  } finally {
    queueing.value = false
  }
}

// --- Actividad de yt-dlp -------------------------------------------------
// Muestra la salida de yt-dlp de una descarga (pkg/youtube/tasklog.go). Se
// pide cada LOG_POLL_MS mientras la vista está abierta y se para al salir.
const LOG_POLL_MS = 2000
const STATUS_RANK = { downloading: 0, queued: 1, paused: 2, failed: 3 }

const ytDownloads = computed(() =>
  (props.downloads || [])
    .filter((d) => d.source === 'youtube')
    .slice()
    .sort(
      (a, b) =>
        (STATUS_RANK[a.status] ?? 9) - (STATUS_RANK[b.status] ?? 9) ||
        (b.updated_at || 0) - (a.updated_at || 0)
    )
    .slice(0, 40)
)

// La elección del usuario manda mientras exista; si no, la que esté bajando.
const logChoice = ref('')
const logTarget = computed(() => {
  const list = ytDownloads.value
  if (logChoice.value && list.some((d) => d.id === logChoice.value))
    return logChoice.value
  return (list.find((d) => d.status === 'downloading') || list[0])?.id || ''
})

const logView = ref(null)
const logBox = ref(null)
let logTimer = null

const statusLabel = (status) =>
  has('downloads.status.' + status) ? t('downloads.status.' + status) : status

const fetchLog = async () => {
  const id = logTarget.value
  if (!id) {
    logView.value = null
    return
  }
  const box = logBox.value
  const atBottom =
    !box || box.scrollHeight - box.scrollTop - box.clientHeight < 40
  try {
    logView.value = await call(
      'YouTubeLog',
      [id, 200],
      `/api/youtube/log?id=${encodeURIComponent(id)}&lines=200`
    )
  } catch {
    return // se vuelve a intentar en el siguiente ciclo
  }
  // Solo baja solo si el usuario ya estaba abajo: no le roba el scroll.
  if (atBottom) {
    await nextTick()
    if (logBox.value) logBox.value.scrollTop = logBox.value.scrollHeight
  }
}

const stopLogPolling = () => {
  if (logTimer) {
    clearInterval(logTimer)
    logTimer = null
  }
}
const startLogPolling = () => {
  stopLogPolling()
  fetchLog()
  logTimer = setInterval(fetchLog, LOG_POLL_MS)
}

watch(
  () => props.active,
  (isActive) => (isActive ? startLogPolling() : stopLogPolling()),
  { immediate: true }
)
// Al cambiar de tarea se pide ya, sin esperar al siguiente ciclo.
watch(logTarget, () => {
  if (props.active) fetchLog()
})
onBeforeUnmount(stopLogPolling)
</script>

<template>
  <div class="youtube-view">
    <section class="hero-card">
      <div class="hero-copy">
        <span class="hero-kicker"
          ><Video :size="14" /> {{ t('youtube.kicker') }}</span
        >
        <h2>{{ t('youtube.title') }}</h2>
        <p>{{ t('youtube.text') }}</p>
      </div>
      <div class="download-form">
        <input
          v-model="url"
          :placeholder="t('youtube.inputPlaceholder')"
          :aria-label="t('youtube.inputAria')"
          :disabled="!ready"
          @keyup.enter="probe"
        />
        <AppButton
          variant="primary"
          :loading="probing"
          :disabled="!ready || !url.trim() || probing"
          @click="probe"
        >
          <span>{{ probing ? t('youtube.probing') : t('youtube.probe') }}</span>
          <Search :size="18" />
        </AppButton>
      </div>
      <small class="form-hint">
        <Folder :size="12" />
        {{ t('youtube.destination', { path: destination }) }}
      </small>
    </section>

    <div v-if="error" class="yt-alert" role="alert">
      <AlertCircle :size="16" />
      <span>{{ error }}</span>
    </div>

    <section class="panel yt-tools">
      <div class="panel-heading">
        <div>
          <span class="eyebrow">{{ t('youtube.toolsTitle') }}</span>
          <h2 v-if="!ready">{{ t('youtube.notInstalled') }}</h2>
        </div>
        <div class="header-actions">
          <AppButton
            variant="secondary"
            size="sm"
            :loading="installing"
            :disabled="installing"
            @click="install"
          >
            <RefreshCw v-if="ready" :size="14" />
            <Download v-else :size="14" />
            <span>
              {{
                installing
                  ? t('youtube.installing')
                  : ready
                    ? t('youtube.update')
                    : t('youtube.install')
              }}
            </span>
          </AppButton>
        </div>
      </div>
      <ul class="yt-tool-list">
        <li>
          <span class="yt-tool-name">{{ t('youtube.ytdlp') }}</span>
          <span :class="ready ? 'yt-ok' : 'yt-missing'">
            <template v-if="ready">
              <CheckCircle2 :size="13" />
              {{ status.ytdlp_version || t('youtube.found') }}
              <small v-if="status.ytdlp_managed"
                >({{ t('youtube.managed') }})</small
              >
            </template>
            <template v-else>{{ t('youtube.notFound') }}</template>
          </span>
        </li>
        <li>
          <span class="yt-tool-name">{{ t('youtube.ffmpeg') }}</span>
          <span :class="hasFFmpeg ? 'yt-ok' : 'yt-missing'">
            <template v-if="hasFFmpeg"
              ><CheckCircle2 :size="13" /> {{ t('youtube.found') }}</template
            >
            <template v-else>{{ t('youtube.notFound') }}</template>
          </span>
        </li>
        <li>
          <span class="yt-tool-name">{{ t('youtube.jsRuntime') }}</span>
          <span :class="status?.js_runtime ? 'yt-ok' : 'yt-missing'">
            <template v-if="status?.js_runtime"
              ><CheckCircle2 :size="13" /> {{ status.js_runtime }}</template
            >
            <template v-else>{{ t('youtube.notFound') }}</template>
          </span>
        </li>
      </ul>
      <p v-if="status && !hasFFmpeg" class="yt-hint">
        <Info :size="13" /> {{ t('youtube.ffmpegHint') }}
      </p>
      <p v-if="status && ready && !status.js_runtime" class="yt-hint">
        <Info :size="13" /> {{ t('youtube.jsHint') }}
      </p>
      <div class="yt-cookies">
        <label for="yt-cookies-browser">{{ t('youtube.cookiesLabel') }}</label>
        <select
          id="yt-cookies-browser"
          :value="props.settings.youtube_cookies_browser || ''"
          @change="setCookiesBrowser($event.target.value)"
        >
          <option value="">{{ t('youtube.cookiesNone') }}</option>
          <option v-for="b in COOKIE_BROWSERS" :key="b" :value="b">
            {{ cookieBrowserLabel(b) }}
          </option>
        </select>
      </div>
      <p class="yt-hint"><Info :size="13" /> {{ t('youtube.cookiesHint') }}</p>
    </section>

    <section v-if="info" class="panel yt-video">
      <div class="yt-video-head">
        <span class="yt-video-icon"><Video :size="22" /></span>
        <div>
          <h2 class="yt-video-title">{{ info.title }}</h2>
          <small>
            <template v-if="info.uploader"
              >{{ t('youtube.by', { name: info.uploader }) }} ·
            </template>
            {{ t('youtube.duration', { d: formatDuration(info.duration) }) }}
          </small>
        </div>
      </div>

      <div v-if="info.limited" class="yt-limited" role="note">
        <p class="yt-hint warn">
          <AlertCircle :size="14" /> {{ t('youtube.limitedHint') }}
        </p>
        <details v-if="info.warnings?.length" class="yt-warnings">
          <summary>{{ t('youtube.warningsTitle') }}</summary>
          <pre>{{ info.warnings.join('\n') }}</pre>
        </details>
      </div>

      <h3 class="yt-section-title">{{ t('youtube.qualityTitle') }}</h3>
      <div
        class="yt-options"
        role="radiogroup"
        :aria-label="t('youtube.qualityTitle')"
      >
        <label
          v-for="opt in info.options"
          :key="opt.format_id"
          class="yt-option"
          :class="{
            selected: selected === opt.format_id,
            disabled: !usable(opt)
          }"
        >
          <input
            v-model="selected"
            type="radio"
            name="yt-quality"
            :value="opt.format_id"
            :disabled="!usable(opt)"
          />
          <span class="yt-option-icon">
            <Music v-if="opt.audio_only" :size="15" />
            <Video v-else :size="15" />
          </span>
          <span class="yt-option-main">
            <strong>{{ optionTitle(opt) }}</strong>
            <small>{{ optionCodecs(opt) }}</small>
          </span>
          <span class="yt-badges">
            <span v-if="opt.hdr" class="yt-badge">{{ t('youtube.hdr') }}</span>
            <span v-if="opt.needs_merge && !hasFFmpeg" class="yt-badge warn">{{
              t('youtube.needsFFmpeg')
            }}</span>
            <span
              v-else-if="!opt.needs_merge && !opt.audio_only"
              class="yt-badge"
              >{{ t('youtube.noMerge') }}</span
            >
          </span>
          <span class="yt-option-size">{{ optionSize(opt) }}</span>
        </label>
      </div>

      <div class="yt-split" :class="{ disabled: !canSplit }">
        <label class="yt-split-toggle">
          <input v-model="split" type="checkbox" :disabled="!canSplit" />
          <span>{{ t('youtube.splitLabel') }}</span>
        </label>
        <template v-if="split && canSplit">
          <div class="yt-split-size">
            <span>{{ t('youtube.partSize') }}</span>
            <input
              v-model.number="partValue"
              type="number"
              min="1"
              step="0.5"
              :aria-label="t('youtube.partSize')"
            />
            <select v-model="partUnit" :aria-label="t('youtube.partSize')">
              <option value="MB">MB</option>
              <option value="GB">GB</option>
            </select>
          </div>
          <p v-if="partSizeMB < MIN_PART_MB" class="yt-hint warn">
            {{ t('youtube.partTooSmall', { min: MIN_PART_MB }) }}
          </p>
          <p v-else-if="plannedParts > 1" class="yt-summary">
            {{ partsSummary }}
          </p>
          <p v-else class="yt-hint">{{ t('youtube.onePart') }}</p>
        </template>
        <p class="yt-hint"><Info :size="13" /> {{ t('youtube.splitHint') }}</p>
      </div>

      <div class="yt-actions">
        <AppButton
          variant="primary"
          :loading="queueing"
          :disabled="!canDownload"
          @click="download"
        >
          <span>{{
            queueing ? t('youtube.adding') : t('youtube.download')
          }}</span>
          <ArrowUpRight :size="18" />
        </AppButton>
      </div>
    </section>

    <section class="panel yt-activity">
      <div class="panel-heading">
        <div>
          <span class="eyebrow">
            <ScrollText :size="14" /> {{ t('youtube.activityTitle') }}
          </span>
        </div>
        <select
          v-if="ytDownloads.length"
          class="yt-activity-select"
          :value="logTarget"
          :aria-label="t('youtube.activityPick')"
          @change="logChoice = $event.target.value"
        >
          <option v-for="d in ytDownloads" :key="d.id" :value="d.id">
            {{ statusLabel(d.status) }} · {{ d.file_name }}
          </option>
        </select>
      </div>
      <p v-if="!ytDownloads.length" class="yt-hint">
        <Info :size="13" /> {{ t('youtube.activityEmpty') }}
      </p>
      <template v-else>
        <div class="yt-activity-meta">
          <span :class="logView?.running ? 'yt-ok' : 'yt-missing'">
            {{
              logView?.running
                ? t('youtube.activityRunning')
                : t('youtube.activityStopped')
            }}
          </span>
          <small v-if="logView?.path">
            {{ t('youtube.activityFile', { path: logView.path }) }}
          </small>
        </div>
        <pre ref="logBox" class="yt-log">{{
          (logView?.lines || []).join('\n') || t('youtube.activityNoLines')
        }}</pre>
      </template>
    </section>
  </div>
</template>

<style scoped>
.youtube-view {
  display: flex;
  flex-direction: column;
  gap: 18px;
}
.form-hint {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  word-break: break-all;
}
.yt-alert {
  display: flex;
  gap: 10px;
  align-items: flex-start;
  padding: 12px 14px;
  border-radius: 12px;
  border: 1px solid rgba(255, 99, 99, 0.35);
  background: rgba(255, 99, 99, 0.08);
  color: #ff8f8f;
  font-size: 13px;
  line-height: 1.45;
}
.yt-alert svg {
  flex-shrink: 0;
  margin-top: 1px;
}
.yt-tool-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 8px;
}
.yt-tool-list li {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  font-size: 13px;
  padding: 8px 12px;
  border-radius: 10px;
  background: var(--user-icon-bg);
}
.yt-tool-name {
  font-weight: 600;
}
.yt-ok,
.yt-missing {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  text-align: right;
}
.yt-ok {
  color: #39db9a;
}
.yt-ok small {
  color: var(--user-text-dim);
}
.yt-missing {
  color: var(--user-text-dim);
}
.yt-hint {
  display: flex;
  gap: 6px;
  align-items: flex-start;
  margin: 10px 0 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--user-text-dim);
}
.yt-hint svg {
  flex-shrink: 0;
  margin-top: 2px;
}
.yt-hint.warn {
  color: #f5b041;
}
.yt-video-head {
  display: flex;
  gap: 14px;
  align-items: center;
  margin-bottom: 18px;
}
.yt-video-icon {
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  flex-shrink: 0;
  border-radius: 12px;
  color: var(--user-accent);
  background: var(--user-icon-bg);
}
.yt-video-title {
  font:
    600 16px 'Space Grotesk',
    sans-serif;
  margin: 0 0 4px;
  overflow-wrap: anywhere;
}
.yt-video-head small {
  color: var(--user-text-dim);
}
.yt-section-title {
  font:
    600 13px 'Space Grotesk',
    sans-serif;
  margin: 0 0 10px;
  color: var(--user-text-dim);
  text-transform: uppercase;
  letter-spacing: 0.4px;
}
.yt-options {
  display: grid;
  gap: 6px;
  max-height: 420px;
  overflow-y: auto;
}
.yt-option {
  display: grid;
  grid-template-columns: auto auto 1fr auto auto;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--user-border);
  cursor: pointer;
  transition:
    border-color 0.15s ease,
    background 0.15s ease;
}
.yt-option:hover {
  border-color: var(--user-border-light);
}
.yt-option.selected {
  border-color: var(--user-accent);
  background: var(--user-icon-bg);
}
.yt-option.disabled {
  opacity: 0.5;
  cursor: not-allowed;
}
.yt-option input {
  accent-color: var(--user-accent);
}
.yt-option-icon {
  color: var(--user-accent);
  display: inline-flex;
}
.yt-option-main {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.yt-option-main strong {
  font-size: 13px;
}
.yt-option-main small {
  font-size: 11px;
  color: var(--user-text-dim);
}
.yt-badges {
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
  justify-content: flex-end;
}
.yt-badge {
  font-size: 10px;
  font-weight: 600;
  padding: 3px 7px;
  border-radius: 20px;
  color: var(--user-accent);
  background: var(--user-icon-bg);
}
.yt-badge.warn {
  color: #f5b041;
}
.yt-option-size {
  font:
    600 12px 'Space Grotesk',
    sans-serif;
  white-space: nowrap;
}
.yt-split {
  margin-top: 18px;
  padding: 14px;
  border-radius: 12px;
  border: 1px dashed var(--user-border-light);
}
.yt-split.disabled {
  opacity: 0.6;
}
.yt-split-toggle {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-weight: 600;
  font-size: 13px;
  cursor: pointer;
}
.yt-split-toggle input {
  accent-color: var(--user-accent);
}
.yt-split-size {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-top: 12px;
  font-size: 13px;
}
.yt-split-size input,
.yt-split-size select {
  width: 90px;
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid var(--user-border);
  background: transparent;
  color: inherit;
  font: inherit;
}
.yt-split-size select {
  width: auto;
}
.yt-cookies {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-top: 14px;
  font-size: 13px;
  font-weight: 600;
}
.yt-cookies select {
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid var(--user-border);
  background: var(--user-icon-bg);
  color: inherit;
  font: inherit;
  font-weight: 500;
}
.yt-limited {
  margin: -6px 0 16px;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid rgba(245, 176, 65, 0.35);
  background: rgba(245, 176, 65, 0.06);
}
.yt-limited .yt-hint {
  margin: 0;
}
.yt-warnings {
  margin-top: 8px;
  font-size: 12px;
}
.yt-warnings summary {
  cursor: pointer;
  color: var(--user-text-dim);
}
.yt-warnings pre {
  margin: 6px 0 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font:
    11px/1.5 ui-monospace,
    'Cascadia Mono',
    Consolas,
    monospace;
  color: var(--user-text-dim);
}
.yt-activity-select {
  max-width: 60%;
  padding: 7px 9px;
  border-radius: 8px;
  border: 1px solid var(--user-border);
  background: var(--user-icon-bg);
  color: inherit;
  font: inherit;
  font-size: 12px;
  text-overflow: ellipsis;
}
.yt-activity-meta {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  font-size: 12px;
  margin-bottom: 8px;
}
.yt-activity-meta small {
  color: var(--user-text-dim);
  overflow-wrap: anywhere;
}
.yt-log {
  margin: 0;
  max-height: 340px;
  overflow: auto;
  padding: 12px;
  border-radius: 10px;
  border: 1px solid var(--user-border);
  background: rgba(0, 0, 0, 0.25);
  font:
    11.5px/1.5 ui-monospace,
    'Cascadia Mono',
    Consolas,
    monospace;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.yt-summary {
  margin: 10px 0 0;
  font:
    600 13px 'Space Grotesk',
    sans-serif;
  color: var(--user-accent);
}
.yt-actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 18px;
}
@media (max-width: 640px) {
  .yt-option {
    grid-template-columns: auto auto 1fr auto;
  }
  .yt-badges {
    grid-column: 3 / -1;
    justify-content: flex-start;
  }
}
</style>
