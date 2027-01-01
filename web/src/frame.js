// The frame around the server: the main switch, the screen for the place in the
// address, and its tray. The address keeps the place, so a reload and the back
// key work: #apps/immich, #server/jobs/backup.service, #home/disk/<id>.
import {unlockScreen} from './unlock.js'
import {phone, deviceTray, offer} from './phone.js'
import {working} from './address.js'
import {appDetails, appsScreen} from './apps.js'
import {diskDetails} from './disks.js'
import {ago} from './format.js'
import {before, homeScreen, lostScreen} from './home.js'
import {jobDetails, serviceDetails} from './jobs.js'
import * as live from './live.js'
import {morph} from './morph.js'
import {nav, title, tray} from './parts.js'
import {parts, serverScreen} from './server.js'
import {h, t, wide} from './ui.js'

const tabs = ['home', 'apps', 'server']

let panel = null, open = null // what the screens can do, and the tray that is out

/* ---------- The place ---------- */

const details = {
  you: (_, id) => deviceTray(panel, id),
  disk: (server, id) => diskDetails(server, id, panel), app: (server, id) => appDetails(server, id),
  machine: (server, id) => appDetails(server, id, true), job: jobDetails, service: serviceDetails,
}

// where gives the place in the address: the tab, a part of it, and what is in the tray.
function where(address = location.hash.slice(1).split('/')) {
  let [tab, a, b] = []
  try {
    [tab, a, b] = address.map(decodeURIComponent)
  } catch { /* somebody typed an address that is none */ }
  if (tab == 'apps') return {tab, tray: a && (b ? ['machine', b] : ['app', a])}
  if (tab == 'server' && a == 'storage') return {tab, part: a}
  if (tab == 'server' && parts.includes(a)) return {tab, part: a, tray: b && {jobs: ['job', b], disks: ['disk', b], you: ['you', b]}[a]}
  if (tab == 'server') return {tab}
  return {tab: 'home', tray: b && Object.hasOwn(details, a) && [a, b]}
}

// On a computer the details of an app are beside the apps, not in a tray.
const hasTray = place => place.tray && !(wide.matches && place.tab == 'apps')

const under = ({tab, part}) => [tab, part].filter(Boolean)

const address = to => to.length == 1 && to[0] == 'home' ? location.pathname : '#' + to.map(encodeURIComponent).join('/')

// go opens a place. If it has a tray, the place below it is one step on the way,
// so that the back key closes the tray first.
function go(...to) {
  const from = where(), next = where(to.map(encodeURIComponent)), same = String(under(from)) == String(under(next))
  if (hasTray(next)) {
    if (!same) history.pushState({in: true}, '', address(under(next)))
    history[hasTray(from) && same ? 'replaceState' : 'pushState']({in: true}, '', address(to))
  } else if (!same || hasTray(from)) history.pushState({in: true}, '', address(to))
  else history.replaceState(history.state, '', address(to))
  draw('forward')
  if (!same) scrollTo(0, 0)
}

// close leaves the tray, or a part of the server on a phone.
function close() {
  const place = where()
  if (!hasTray(place) && !place.part) return
  if (history.state?.in) return history.back()
  history.replaceState(null, '', address(hasTray(place) ? under(place) : [place.tab]))
  draw('backward')
}

/* ---------- The screen ---------- */

const brand = h('div', {class: 'brand'}), main = nav(tabs, go), screen = h('main', {class: 'screen'})
const frame = h('div', {class: 'frame'}, h('nav', {class: 'front', 'aria-label': t('nav.main')}, brand, main), screen)
let mode = '' // what the screen shows now

// Disk setup has its own steps. Keep them through a live status update.
// Leaving this route drops the draft, including any unsubmitted keys.
function storageScreen(panel, state) {
  const slot = h('div', {class: 'storage-flow'}, title(t('store.open'), '', t('page.loading')))
  slot.live = state
  slot.take = next => {
    slot.live = next.live
    panel.storage?.update(next.live)
  }
  queueMicrotask(async () => {
    if (!slot.isConnected) return
    try {
      const storage = await import('./storage/storage.js')
      if (slot.isConnected && panel.active()) panel.storage = storage.start(panel, slot, slot.live)
    } catch {
      if (slot.isConnected) slot.replaceChildren(title(t('store.open'), 'warn', t('error.other')),
        h('button', {class: 'link', onclick: close}, t('key.back')))
    }
  })
  return slot
}

function content(state, place) {
  const {server} = state, picked = place.tray?.[1]
  if (place.part == 'storage' && (server || panel.storage)) return ['storage', storageScreen(panel, state)]
  if (state.mode == 'lost') return ['lost', lostScreen(state, () => live.ask(true))]
  if (!server) return ['before', before(state)]
  if (place.tab == 'home') {
    const home = homeScreen(state, go)
    if (state.mode == 'good' && !server.findings.length && panel.offer) home.firstElementChild.after(offer(panel))
    if (panel.diskSetup && state.mode == 'good') home.firstElementChild.after(
      h('button', {class: 'link', 'data-key': 'setup', onclick: () => { panel.diskSetup = false; go('server', 'storage') }}, t('store.open')))
    return ['home', home]
  }
  if (place.tab == 'server') return [wide.matches ? 'server' : `server ${place.part}`, serverScreen(server, go, wide.matches, place.part, panel)]
  return ['apps', h('div', {class: 'inner'}, !wide.matches && title(t('nav.apps')), appsScreen(server, go, wide.matches, picked, place.tray?.[0] == 'machine'))]
}

function draw(way = '') {
  if (!panel) return
  const state = live.now(), place = where(), stale = ['wait', 'blind'].includes(state.mode)
  // This page may ask the safe address that the server had when the page came.
  if (state.server) phone(panel, state.server.address, state.server.now)
  if (state.server) panel.allowed ??= panel.cameIn && state.server.address?.domain || ''
  if (place.part != 'alerts') panel.alerts = null
  if (place.part != 'address' && !panel.turn?.domain) panel.turn = null
  const recovery = place.part == 'storage' && panel.person.role == 'owner' &&
    (state.server?.unlock?.readOnly || ['missing', 'unknown', 'closed'].includes(state.server?.unlock?.state))
  const lock = !recovery && unlockScreen(state, panel)
  const [name, inside] = lock ? ['unlock', lock] : content(state, place), old = screen.firstElementChild, focus = document.activeElement, first = !frame.isConnected
  const full = !!lock || name == 'storage'
  if (name != 'storage') clearStorage()
  const body = h('div', {class: `body ${way}`, 'data-key': full ? name : `${name} ${wide.matches}`}, inside)
  frame.classList.toggle('locked', full)
  const oldHeading = old?.querySelector('h1')?.textContent
  mode = state.mode
  const opening = lock && !state.unreachable && ['opening', 'mounting', 'mount'].includes(state.server?.unlock?.state)
  live.often(opening ? 'unlock' : !lock && place.part == 'address' && working(state.server?.address) && 'address')
  if (old?.dataset.key == body.dataset.key) {
    body.className = old.className // so that it does not come in again
    morph(old, body)
  } else screen.replaceChildren(body)
  screen.className = `screen at-${place.tab}${stale || lock && (state.unreachable || state.mode == 'lost') ? ' stale' : ''}`
  brand.textContent = state.server?.facts.host ?? ''
  main.show(place.tab)
  if (first) document.querySelector('#app').replaceChildren(frame)
  const heading = screen.querySelector('h1')
  document.title = `${heading.textContent} | KnurlOS`
  // The focus stays where it is, for example on the main switch, if that is still there.
  if (first || !focus.isConnected || way && focus == document.body || lock && heading.textContent != oldHeading) heading.focus({preventScroll: true})
  drawTray(state, lock ? {} : place, stale)
}

function drawTray(state, place, stale) {
  const want = state.server && state.mode != 'lost' && hasTray(place) ? place.tray : null
  if (open && open.name != String(want)) {
    open.leave()
    open = null
  }
  if (!want) return
  const [top, ...body] = details[want[0]](state.server, want[1])
  open ??= tray(String(want), top, body, close)
  open.fill(top, body, stale)
}

// tick runs each second. The time since the last answer grows, and an old one is no proof.
function tick() {
  const state = live.now()
  if (state.mode != mode || mode == 'lost') return draw()
  const when = screen.querySelector('.when')
  if (when) when.textContent = t('home.checked', {time: ago(state.age)})
}

/* ---------- In and out ---------- */

// enter shows the server to a person. does has what the screens cannot do alone:
// signOut, and out for a session that ended.
export function enter(person, does, diskSetup) {
  if (panel) return draw('backward')
  panel = {...does, person, diskSetup, go, ask: live.ask, close, draw, hasAlerts: parts.includes('alerts'), active() { return panel === this }}
  if (person.role != 'owner') return draw()
  live.start({draw: () => draw(), tick, out: does.out})
  setTimeout(() => panel && !frame.isConnected && draw(), 300) // a fast answer comes first
}

function clearStorage() {
  panel.storage?.close()
  panel.storage = null
}

// leave takes all of the server off the screen, also out of the address.
export function leave() {
  if (!panel) return
  clearStorage()
  panel = null
  live.stop()
  for (const e of document.querySelectorAll('dialog')) e.remove()
  open = null
  mode = ''
  brand.textContent = ''
  screen.replaceChildren()
  frame.remove()
  history.replaceState(null, '', location.pathname)
}

function checkNetwork() {
  if (!panel?.tested) return
  panel.tested = null
  if (!document.hidden) draw()
}
addEventListener('online', checkNetwork)
navigator.connection?.addEventListener('change', checkNetwork)
document.addEventListener('visibilitychange', () => { if (!document.hidden) checkNetwork() })
wide.addEventListener('change', () => draw())
