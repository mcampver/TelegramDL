<script setup>
// Vista de la integración con @JLySearch_bot.
//
// Izquierda: la Pyroshell (la carpeta del usuario en el servidor del bot),
// construida a partir del último /ls que contestó el bot. Derecha: el chat
// con el bot tal cual, con sus botones pulsables, para todo lo que no tiene
// pantalla propia (enlaces de YouTube, magnets, /settings...).
//
// El estado vive en el servidor (pkg/jly). Esta vista solo lo pide cuando
// cambia la revisión que llega por WebSocket (prop jlyRev) o al activarse; no
// hay watchers cruzados ni copias que sincronizar.
import { computed, nextTick, ref, watch } from 'vue'
import {
  AlertCircle,
  Archive,
  ArrowUp,
  CheckCircle2,
  Clock3,
  CloudServer,
  Copy,
  Download,
  ExternalLink,
  FileText,
  FolderOpen,
  FolderPlus,
  HelpCircle,
  Loader2,
  MoveIcon,
  Pencil,
  RefreshCw,
  Send,
  Settings2,
  Trash2
} from '../icons'
import { useAuthToken } from '../composables/useAuthToken'
import { openExternal } from '../composables/useExternalLink'
import { useI18n } from '../i18n'
import AppButton from '../components/AppButton.vue'

const { authHeaders } = useAuthToken()
const { t } = useI18n()

const props = defineProps({
  notify: { type: Function, default: () => {} },
  active: { type: Boolean, default: false },
  jlyRev: { type: Number, default: 0 }
})

const state = ref({ ready: false, messages: [], listing: null, rev: 0 })
const loading = ref(false)
const loadedOnce = ref(false)
const busy = ref(false)
const input = ref('')
const selected = ref(new Set())
const chatBox = ref(null)
const dialog = ref(null) // { kind, entry, fields..., error }

const api = async (url, options = {}) => {
  const res = await fetch(url, {
    ...options,
    headers: {
      'Content-Type': 'application/json',
      ...(options.headers || {}),
      ...authHeaders()
    }
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error(data.detail || data.error || res.statusText)
  return data
}

// Solo http(s): los enlaces vienen del bot y no se ponen en un href sin
// filtrar (un «javascript:» se ejecutaría al pulsarlo).
const safeUrl = (url) => (/^https?:\/\//i.test(url || '') ? url : '')

const scrollChatToEnd = async () => {
  await nextTick()
  const el = chatBox.value
  if (el) el.scrollTop = el.scrollHeight
}

const applyState = (data) => {
  if (!data || !Array.isArray(data.messages)) return
  const wasAtEnd =
    !chatBox.value ||
    chatBox.value.scrollHeight -
      chatBox.value.scrollTop -
      chatBox.value.clientHeight <
      80
  const prevCount = state.value.messages.length
  state.value = data
  // Si cambia el listado, la selección por número deja de tener sentido.
  selected.value = new Set()
  if (wasAtEnd || prevCount === 0) scrollChatToEnd()
}

let loadPending = false
const load = async () => {
  if (loading.value) {
    loadPending = true
    return
  }
  loading.value = true
  try {
    applyState(await api('/api/jly/state'))
  } catch (err) {
    props.notify(err.message, true)
  } finally {
    loading.value = false
    loadedOnce.value = true
    if (loadPending) {
      loadPending = false
      load()
    }
  }
}

// Una sola dirección: la revisión del servidor manda; la vista solo lee.
watch(
  () => [props.active, props.jlyRev],
  ([active, rev]) => {
    if (!active) return
    if (!loadedOnce.value || rev !== state.value.rev) load()
  },
  { immediate: true }
)

const run = async (body, okMsg) => {
  busy.value = true
  try {
    applyState(
      await api('/api/jly/op', { method: 'POST', body: JSON.stringify(body) })
    )
    if (okMsg) props.notify(okMsg)
    return true
  } catch (err) {
    props.notify(err.message, true)
    return false
  } finally {
    busy.value = false
  }
}

const send = async () => {
  const text = input.value.trim()
  if (!text || busy.value) return
  busy.value = true
  try {
    applyState(
      await api('/api/jly/send', {
        method: 'POST',
        body: JSON.stringify({ text })
      })
    )
    input.value = ''
    scrollChatToEnd()
  } catch (err) {
    props.notify(err.message, true)
  } finally {
    busy.value = false
  }
}

const sendCommand = (text) => {
  input.value = text
  send()
}

// data llega del servidor en base64 (así serializa Go un []byte) y se
// devuelve tal cual.
const click = async (msg, button) => {
  if (button.url) {
    const url = safeUrl(button.url)
    if (url) window.open(url, '_blank', 'noopener')
    return
  }
  busy.value = true
  try {
    const res = await api('/api/jly/click', {
      method: 'POST',
      body: JSON.stringify({ message_id: msg.id, data: button.data })
    })
    props.notify(res.answer || t('jly.clickSent'))
  } catch (err) {
    props.notify(err.message, true)
  } finally {
    busy.value = false
  }
}

const downloadMessage = async (msg) => {
  try {
    await api('/api/jly/download', {
      method: 'POST',
      body: JSON.stringify({ message_id: msg.id })
    })
    props.notify(t('jly.queued'))
    load()
  } catch (err) {
    props.notify(err.message, true)
  }
}

// El bot a veces deja un mensaje vacío (sin texto, archivo ni botones)
// mientras prepara otro: no aporta nada y se queda como burbuja en blanco.
const visibleMessages = computed(() =>
  state.value.messages.filter(
    (m) => m.text || m.file || (m.buttons && m.buttons.length)
  )
)

const listing = computed(() => state.value.listing)
const entries = computed(() => listing.value?.entries || [])
const folders = computed(() => entries.value.filter((e) => e.is_dir))

const toggleSelect = (index) => {
  const next = new Set(selected.value)
  if (next.has(index)) next.delete(index)
  else next.add(index)
  selected.value = next
}

// El bot solo borra rangos «a-b»: la selección tiene que ser seguida, porque
// borrar uno a uno renumera el resto y acabaría borrando lo que no toca.
const selectionRange = computed(() => {
  const list = [...selected.value].sort((a, b) => a - b)
  if (!list.length) return null
  for (let i = 1; i < list.length; i++) {
    if (list[i] !== list[i - 1] + 1)
      return { invalid: true, count: list.length }
  }
  return { from: list[0], to: list[list.length - 1], count: list.length }
})

const copyLink = async (url) => {
  try {
    await navigator.clipboard.writeText(url)
    props.notify(t('jly.linkCopied'))
  } catch (err) {
    props.notify(err.message, true)
  }
}

// --- Diálogos -------------------------------------------------------------

const openDialog = (kind, entry = null, extra = {}) => {
  dialog.value = {
    kind,
    entry,
    name: kind === 'rename' ? entry?.name || '' : '',
    target: folders.value.find((f) => f.index !== entry?.index)?.index ?? null,
    size: '',
    password: '',
    typed: '',
    error: '',
    ...extra
  }
}

const closeDialog = () => {
  dialog.value = null
}

const folderNameOk = (name) =>
  /^[\p{L}\p{N} ]+$/u.test(name) && name.trim() !== ''

const submitDialog = async () => {
  const d = dialog.value
  if (!d) return
  d.error = ''
  let body = null
  switch (d.kind) {
    case 'mkdir':
      if (!folderNameOk(d.name)) {
        d.error = t('jly.bad.folderName')
        return
      }
      body = { op: 'mkdir', name: d.name.trim() }
      break
    case 'rename': {
      const name = d.name.trim()
      if (!name || /[/\\]/.test(name) || /^\d/.test(name)) {
        d.error = t('jly.bad.name')
        return
      }
      body = { op: 'rename', index: d.entry.index, name }
      break
    }
    case 'move':
      if (d.target === null || d.target === d.entry.index) return
      body = { op: 'move', index: d.entry.index, to: Number(d.target) }
      break
    case 'seven': {
      body = { op: 'seven', index: d.entry.index }
      if (String(d.size).trim() !== '') {
        const n = Number(d.size)
        if (!Number.isInteger(n) || n < 50 || n > 1000000) {
          d.error = t('jly.bad.size')
          return
        }
        body.size_mb = n
      }
      if (d.password) {
        if (/\s/.test(d.password) || /^\d+$/.test(d.password)) {
          d.error = t('jly.bad.password')
          return
        }
        body.password = d.password
      }
      break
    }
    case 'rm':
      body = { op: 'rm', index: d.entry.index }
      break
    case 'rmRange':
      body = { op: 'rm', index: d.from, to: d.to }
      break
    case 'deleteall':
      if (d.typed.trim() !== t('jly.deleteAllWord')) return
      body = { op: 'deleteall' }
      break
    case 'upload':
      body = { op: 'upload', index: d.entry.index }
      break
  }
  if (body && (await run(body, t('jly.sentOk')))) closeDialog()
}

const dialogTitle = computed(() => {
  const d = dialog.value
  if (!d) return ''
  return {
    mkdir: t('jly.newFolder'),
    rename: t('jly.rename'),
    move: t('jly.move'),
    seven: t('jly.compress'),
    rm: t('jly.delete'),
    rmRange: t('jly.delete'),
    deleteall: t('jly.deleteAll'),
    upload: t('jly.downloadToPc')
  }[d.kind]
})

const isDanger = computed(() =>
  ['rm', 'rmRange', 'deleteall'].includes(dialog.value?.kind)
)

const formatTime = (unix) =>
  unix
    ? new Date(unix * 1000).toLocaleTimeString([], {
        hour: '2-digit',
        minute: '2-digit'
      })
    : ''

const formatSize = (bytes) => {
  if (!bytes) return ''
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let n = bytes
  let i = 0
  while (n >= 1024 && i < units.length - 1) {
    n /= 1024
    i++
  }
  return `${n.toFixed(i ? 1 : 0)} ${units[i]}`
}
</script>

<template>
  <div class="jly-view">
    <section class="panel jly-head">
      <div class="panel-heading">
        <div>
          <span class="eyebrow"
            ><CloudServer :size="12" /> {{ t('jly.kicker') }}</span
          >
          <h2>{{ t('jly.title') }}</h2>
          <p class="subtitle">{{ t('jly.subtitle') }}</p>
        </div>
        <div class="jly-head-actions">
          <AppButton
            variant="secondary"
            size="sm"
            :disabled="busy"
            @click="sendCommand('/settings')"
          >
            <Settings2 :size="14" /> <span>{{ t('jly.botSettings') }}</span>
          </AppButton>
          <AppButton
            variant="secondary"
            size="sm"
            :disabled="busy"
            @click="sendCommand('/help')"
          >
            <HelpCircle :size="14" /> <span>{{ t('jly.help') }}</span>
          </AppButton>
        </div>
      </div>
      <div v-if="loadedOnce && !state.ready" class="jly-alert">
        <AlertCircle :size="14" />
        <span
          >{{ t('jly.notReady')
          }}<template v-if="state.error">: {{ state.error }}</template></span
        >
      </div>
      <div v-if="state.expecting" class="jly-expecting">
        <Loader2 :size="14" class="spin" /> {{ t('jly.expecting') }}
      </div>
    </section>

    <div class="jly-grid">
      <!-- Pyroshell -->
      <section class="panel jly-shell">
        <div class="jly-section-title">
          <h3><FolderOpen :size="16" /> {{ t('jly.shell') }}</h3>
          <div class="jly-toolbar">
            <AppButton
              variant="icon"
              size="sm"
              :title="t('jly.refresh')"
              :disabled="busy"
              @click="run({ op: 'ls' })"
            >
              <RefreshCw :size="15" />
            </AppButton>
            <AppButton
              variant="icon"
              size="sm"
              :title="t('jly.back')"
              :disabled="busy || !listing || listing.location === '/'"
              @click="run({ op: 'back' })"
            >
              <ArrowUp :size="15" />
            </AppButton>
            <AppButton
              variant="icon"
              size="sm"
              :title="t('jly.newFolder')"
              :disabled="busy"
              @click="openDialog('mkdir')"
            >
              <FolderPlus :size="15" />
            </AppButton>
            <AppButton
              variant="icon"
              size="sm"
              tone="danger"
              :title="t('jly.deleteAll')"
              :disabled="busy || !entries.length || listing?.location !== '/'"
              @click="openDialog('deleteall')"
            >
              <Trash2 :size="15" />
            </AppButton>
          </div>
        </div>

        <dl v-if="listing" class="jly-meta">
          <div>
            <dt>{{ t('jly.location') }}</dt>
            <dd class="mono">{{ listing.location }}</dd>
          </div>
          <div>
            <dt>{{ t('jly.plan') }}</dt>
            <dd>{{ listing.plan }}</dd>
          </div>
          <div>
            <dt>{{ t('jly.time') }}</dt>
            <dd>{{ listing.time }}</dd>
          </div>
          <div>
            <dt>{{ t('jly.code') }}</dt>
            <dd class="mono">{{ listing.code }}</dd>
          </div>
        </dl>

        <p v-if="!listing" class="jly-empty">
          <Loader2 v-if="loading && !loadedOnce" :size="14" class="spin" />
          {{ loadedOnce ? t('jly.noListing') : t('jly.loading') }}
        </p>
        <p v-else-if="!entries.length" class="jly-empty">
          {{ t('jly.emptyFolder') }}
        </p>

        <ul v-else class="jly-entries">
          <li
            v-for="entry in entries"
            :key="entry.index"
            :class="{ selected: selected.has(entry.index) }"
          >
            <input
              type="checkbox"
              :checked="selected.has(entry.index)"
              :aria-label="entry.name"
              @change="toggleSelect(entry.index)"
            />
            <span class="jly-idx mono">{{ entry.index }}</span>
            <component
              :is="entry.is_dir ? FolderOpen : FileText"
              :size="16"
              class="jly-kind"
            />
            <button
              v-if="entry.is_dir"
              class="jly-name link"
              :title="t('jly.open')"
              :disabled="busy"
              @click="run({ op: 'cd', index: entry.index })"
            >
              {{ entry.name }}
            </button>
            <span v-else class="jly-name">{{ entry.name }}</span>
            <span class="jly-size">{{ entry.size }}</span>
            <div class="jly-actions">
              <template v-if="!entry.is_dir">
                <AppButton
                  variant="icon"
                  size="sm"
                  tone="primary"
                  :title="t('jly.downloadToPc')"
                  :disabled="busy"
                  @click="openDialog('upload', entry)"
                >
                  <Download :size="14" />
                </AppButton>
                <a
                  v-if="safeUrl(entry.url)"
                  class="btn btn--icon btn--size-sm"
                  :href="safeUrl(entry.url)"
                  target="_blank"
                  rel="noopener noreferrer"
                  :title="t('jly.openLink')"
                  @click="openExternal(safeUrl(entry.url), $event)"
                >
                  <ExternalLink :size="14" />
                </a>
                <AppButton
                  v-if="safeUrl(entry.url)"
                  variant="icon"
                  size="sm"
                  :title="t('jly.copyLink')"
                  @click="copyLink(entry.url)"
                >
                  <Copy :size="14" />
                </AppButton>
              </template>
              <AppButton
                variant="icon"
                size="sm"
                :title="t('jly.compress')"
                :disabled="busy"
                @click="openDialog('seven', entry)"
              >
                <Archive :size="14" />
              </AppButton>
              <AppButton
                variant="icon"
                size="sm"
                :title="t('jly.rename')"
                :disabled="busy"
                @click="openDialog('rename', entry)"
              >
                <Pencil :size="14" />
              </AppButton>
              <AppButton
                variant="icon"
                size="sm"
                :title="t('jly.move')"
                :disabled="
                  busy || !folders.some((f) => f.index !== entry.index)
                "
                @click="openDialog('move', entry)"
              >
                <MoveIcon :size="14" />
              </AppButton>
              <AppButton
                variant="icon"
                size="sm"
                tone="danger"
                :title="t('jly.delete')"
                :disabled="busy"
                @click="openDialog('rm', entry)"
              >
                <Trash2 :size="14" />
              </AppButton>
            </div>
          </li>
        </ul>

        <div v-if="selectionRange" class="jly-selection">
          <span v-if="selectionRange.invalid" class="jly-hint">{{
            t('jly.selectionNotContiguous')
          }}</span>
          <AppButton
            v-else
            size="sm"
            tone="danger"
            :disabled="busy"
            @click="
              openDialog('rmRange', null, {
                from: selectionRange.from,
                to: selectionRange.to
              })
            "
          >
            <Trash2 :size="14" />
            <span>{{
              t('jly.deleteSelection', { n: selectionRange.count })
            }}</span>
          </AppButton>
        </div>
      </section>

      <!-- Chat -->
      <section class="panel jly-chat">
        <div class="jly-section-title">
          <h3><Send :size="16" /> {{ t('jly.chat') }}</h3>
          <AppButton
            variant="icon"
            size="sm"
            :title="t('jly.refresh')"
            :disabled="loading"
            @click="load"
          >
            <RefreshCw :size="15" :class="{ spin: loading }" />
          </AppButton>
        </div>

        <div ref="chatBox" class="jly-messages">
          <p v-if="!visibleMessages.length" class="jly-empty">
            {{ t('jly.noMessages') }}
          </p>
          <article
            v-for="msg in visibleMessages"
            :key="msg.id"
            class="jly-msg"
            :class="[msg.out ? 'out' : 'in', `kind-${msg.kind}`]"
          >
            <header>
              <strong>{{ msg.out ? t('jly.you') : t('jly.bot') }}</strong>
              <span
                >{{ formatTime(msg.date)
                }}<template v-if="msg.edit">
                  · {{ t('jly.edited') }}</template
                ></span
              >
            </header>
            <p v-if="msg.text" class="jly-text">
              <template v-for="(seg, i) in msg.segments" :key="i">
                <a
                  v-if="safeUrl(seg.url)"
                  :href="safeUrl(seg.url)"
                  target="_blank"
                  rel="noopener noreferrer"
                  @click="openExternal(safeUrl(seg.url), $event)"
                  >{{ seg.text }}</a
                ><code v-else-if="seg.code">{{ seg.text }}</code
                ><strong v-else-if="seg.bold">{{ seg.text }}</strong
                ><template v-else>{{ seg.text }}</template>
              </template>
            </p>
            <div
              v-if="msg.kind === 'progress'"
              class="jly-progress"
              :aria-valuenow="msg.progress"
              role="progressbar"
            >
              <span
                :style="{ width: `${Math.min(100, msg.progress || 0)}%` }"
              ></span>
            </div>
            <div v-if="msg.file" class="jly-file">
              <FileText :size="14" />
              <span class="jly-file-name">{{ msg.file.name }}</span>
              <span class="jly-size">{{ formatSize(msg.file.size) }}</span>
              <span v-if="msg.queued_id" class="jly-queued"
                ><CheckCircle2 :size="13" /> {{ t('jly.queued') }}</span
              >
              <AppButton
                v-else-if="!msg.out"
                size="sm"
                @click="downloadMessage(msg)"
              >
                <Download :size="13" /> <span>{{ t('jly.download') }}</span>
              </AppButton>
            </div>
            <div v-if="msg.buttons?.length" class="jly-buttons">
              <div
                v-for="(row, r) in msg.buttons"
                :key="r"
                class="jly-button-row"
              >
                <button
                  v-for="(b, c) in row"
                  :key="c"
                  class="jly-bot-button"
                  :disabled="busy"
                  @click="click(msg, b)"
                >
                  {{ b.text }}<ExternalLink v-if="b.url" :size="11" />
                </button>
              </div>
            </div>
          </article>
        </div>

        <form class="jly-compose" @submit.prevent="send">
          <textarea
            v-model="input"
            rows="2"
            :placeholder="t('jly.inputPlaceholder')"
            maxlength="4096"
            @keydown.enter.exact.prevent="send"
          ></textarea>
          <AppButton
            type="submit"
            :loading="busy"
            :disabled="!input.trim() || busy"
          >
            <Loader2 v-if="busy" :size="14" class="spin" />
            <Send v-else :size="14" />
            <span>{{ busy ? t('jly.sending') : t('jly.send') }}</span>
          </AppButton>
        </form>
      </section>
    </div>

    <!-- Diálogo de operación -->
    <div v-if="dialog" class="jly-dialog-backdrop" @click.self="closeDialog">
      <form
        class="jly-dialog panel"
        role="dialog"
        aria-modal="true"
        @submit.prevent="submitDialog"
      >
        <h3>{{ dialogTitle }}</h3>

        <template v-if="dialog.kind === 'mkdir'">
          <label
            >{{ t('jly.folderName') }}<input v-model="dialog.name" autofocus
          /></label>
          <small>{{ t('jly.folderNameHint') }}</small>
        </template>

        <template v-else-if="dialog.kind === 'rename'">
          <label
            >{{ t('jly.newName') }}<input v-model="dialog.name" autofocus
          /></label>
          <small>{{ t('jly.newNameHint') }}</small>
        </template>

        <template v-else-if="dialog.kind === 'move'">
          <p class="mono">{{ dialog.entry.name }}</p>
          <label>
            {{ t('jly.moveTarget') }}
            <select v-model="dialog.target">
              <option
                v-for="f in folders.filter(
                  (x) => x.index !== dialog.entry.index
                )"
                :key="f.index"
                :value="f.index"
              >
                {{ f.index }} · {{ f.name }}
              </option>
            </select>
          </label>
        </template>

        <template v-else-if="dialog.kind === 'seven'">
          <p class="mono">{{ dialog.entry.name }}</p>
          <label
            >{{ t('jly.splitSize')
            }}<input
              v-model="dialog.size"
              inputmode="numeric"
              placeholder="1500"
          /></label>
          <small>{{ t('jly.splitSizeHint') }}</small>
          <label
            >{{ t('jly.password')
            }}<input v-model="dialog.password" type="text" autocomplete="off"
          /></label>
          <small>{{ t('jly.passwordHint') }}</small>
        </template>

        <template v-else-if="dialog.kind === 'upload'">
          <p class="mono">{{ dialog.entry.name }}</p>
          <p>{{ t('jly.downloadToPcHint') }}</p>
        </template>

        <p v-else-if="dialog.kind === 'rm'">
          {{ t('jly.deleteConfirm', { name: dialog.entry.name }) }}
        </p>
        <p v-else-if="dialog.kind === 'rmRange'">
          {{
            t('jly.deleteRangeConfirm', { from: dialog.from, to: dialog.to })
          }}
        </p>

        <template v-else-if="dialog.kind === 'deleteall'">
          <p>{{ t('jly.deleteAllConfirm') }}</p>
          <input
            v-model="dialog.typed"
            autofocus
            :placeholder="t('jly.deleteAllWord')"
          />
        </template>

        <p v-if="dialog.error" class="jly-dialog-error">
          <AlertCircle :size="13" /> {{ dialog.error }}
        </p>

        <div class="jly-dialog-actions">
          <AppButton type="button" variant="secondary" @click="closeDialog">{{
            t('jly.cancel')
          }}</AppButton>
          <AppButton
            type="submit"
            :tone="isDanger ? 'danger' : 'primary'"
            :loading="busy"
            :disabled="
              busy ||
              (dialog.kind === 'deleteall' &&
                dialog.typed.trim() !== t('jly.deleteAllWord'))
            "
          >
            <Clock3 v-if="busy" :size="14" class="spin" />
            {{ t('jly.confirm') }}
          </AppButton>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.jly-view {
  display: flex;
  flex-direction: column;
  gap: 18px;
}
.jly-head .panel-heading {
  margin-bottom: 0;
  gap: 16px;
  flex-wrap: wrap;
}
.jly-head .subtitle {
  color: var(--user-text-dim);
  margin: 6px 0 0;
  font-size: 13px;
}
.jly-head-actions {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.jly-alert,
.jly-expecting {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 14px;
  padding: 10px 12px;
  border-radius: 10px;
  font-size: 13px;
}
.jly-alert {
  background: rgba(239, 68, 68, 0.12);
  color: #fca5a5;
}
.jly-expecting {
  background: var(--user-surface-light);
  color: var(--user-accent);
}
.jly-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.1fr) minmax(0, 1fr);
  gap: 18px;
  align-items: start;
}
@media (max-width: 1100px) {
  .jly-grid {
    grid-template-columns: 1fr;
  }
}
.jly-section-title {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-bottom: 12px;
}
.jly-section-title h3 {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  font: 600 15px 'Space Grotesk';
  color: var(--user-text);
}
.jly-toolbar {
  display: flex;
  gap: 4px;
}
.jly-meta {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 8px;
  margin: 0 0 14px;
}
.jly-meta div {
  background: var(--user-surface-light);
  border: 1px solid var(--user-border-light);
  border-radius: 10px;
  padding: 8px 10px;
  min-width: 0;
}
.jly-meta dt {
  font-size: 11px;
  color: var(--user-text-dim);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}
.jly-meta dd {
  margin: 2px 0 0;
  font-size: 13px;
  color: var(--user-text);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.mono {
  font-family: ui-monospace, 'Cascadia Code', Consolas, monospace;
}
.jly-empty {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--user-text-dim);
  font-size: 13px;
  padding: 18px 4px;
  margin: 0;
}
.jly-entries {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.jly-entries li {
  display: grid;
  grid-template-columns: auto 26px 18px minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border-radius: 10px;
  border: 1px solid transparent;
}
.jly-entries li:hover,
.jly-entries li.selected {
  background: var(--user-surface-light);
  border-color: var(--user-border-light);
}
.jly-idx {
  color: var(--user-text-dim);
  font-size: 12px;
  text-align: right;
}
.jly-kind {
  color: var(--user-accent);
}
.jly-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--user-text);
  font-size: 13.5px;
  text-align: left;
}
.jly-name.link {
  background: none;
  border: 0;
  padding: 0;
  cursor: pointer;
  font: inherit;
  font-size: 13.5px;
}
.jly-name.link:hover {
  color: var(--user-accent);
  text-decoration: underline;
}
.jly-size {
  color: var(--user-text-dim);
  font-size: 12px;
  white-space: nowrap;
}
.jly-actions {
  display: flex;
  gap: 2px;
}
.jly-selection {
  margin-top: 12px;
  display: flex;
  justify-content: flex-end;
}
.jly-hint {
  font-size: 12px;
  color: var(--user-text-dim);
}
.jly-messages {
  height: min(60vh, 620px);
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding-right: 4px;
}
.jly-msg {
  max-width: 92%;
  padding: 10px 12px;
  border-radius: 12px;
  background: var(--user-surface-light);
  border: 1px solid var(--user-border-light);
  font-size: 13px;
  color: var(--user-text);
}
.jly-msg.out {
  align-self: flex-end;
  background: var(--user-icon-bg);
}
.jly-msg.kind-error {
  border-color: rgba(239, 68, 68, 0.5);
}
.jly-msg.kind-done {
  border-color: rgba(34, 197, 94, 0.45);
}
.jly-msg header {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  font-size: 11px;
  color: var(--user-text-dim);
  margin-bottom: 4px;
}
.jly-text {
  margin: 0;
  white-space: pre-wrap;
  word-break: break-word;
  line-height: 1.45;
}
.jly-text a {
  color: var(--user-accent);
}
.jly-text code {
  font-family: ui-monospace, Consolas, monospace;
  font-size: 12px;
}
.jly-progress {
  height: 6px;
  border-radius: 99px;
  background: var(--user-border);
  overflow: hidden;
  margin-top: 8px;
}
.jly-progress span {
  display: block;
  height: 100%;
  background: var(--user-accent);
  transition: width 0.4s ease;
}
.jly-file {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 8px;
  flex-wrap: wrap;
}
.jly-file-name {
  font-weight: 600;
  word-break: break-all;
}
.jly-queued {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  color: #86efac;
  font-size: 12px;
}
.jly-buttons {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 10px;
}
.jly-button-row {
  display: flex;
  gap: 6px;
}
.jly-bot-button {
  flex: 1;
  display: inline-flex;
  justify-content: center;
  align-items: center;
  gap: 4px;
  padding: 7px 10px;
  border-radius: 8px;
  border: 1px solid var(--user-border);
  background: var(--user-surface);
  color: var(--user-text);
  font-size: 12.5px;
  cursor: pointer;
}
.jly-bot-button:hover:not(:disabled) {
  border-color: var(--user-accent);
  color: var(--user-accent);
}
.jly-bot-button:disabled {
  opacity: 0.55;
  cursor: wait;
}
.jly-compose {
  display: flex;
  gap: 8px;
  align-items: flex-end;
  margin-top: 12px;
}
.jly-compose textarea {
  flex: 1;
  resize: vertical;
  min-height: 44px;
  padding: 10px 12px;
  border-radius: 10px;
  border: 1px solid var(--user-border);
  background: var(--user-bg-base);
  color: var(--user-text);
  font: inherit;
  font-size: 13px;
}
.jly-dialog-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.55);
  display: grid;
  place-items: center;
  z-index: 50;
  padding: 16px;
}
.jly-dialog {
  width: min(420px, 100%);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.jly-dialog h3 {
  margin: 0 0 4px;
  font: 600 16px 'Space Grotesk';
  color: var(--user-text);
}
.jly-dialog p {
  margin: 0;
  font-size: 13px;
  color: var(--user-text);
}
.jly-dialog label {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 12px;
  color: var(--user-text-dim);
}
.jly-dialog input,
.jly-dialog select {
  padding: 9px 10px;
  border-radius: 9px;
  border: 1px solid var(--user-border);
  background: var(--user-bg-base);
  color: var(--user-text);
  font: inherit;
  font-size: 13px;
}
.jly-dialog small {
  font-size: 11.5px;
  color: var(--user-text-dim);
  margin-top: -4px;
}
.jly-dialog-error {
  display: flex;
  align-items: center;
  gap: 6px;
  color: #fca5a5 !important;
}
.jly-dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 6px;
}
</style>
