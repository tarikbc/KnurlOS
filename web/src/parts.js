// The parts of the design system that show a server: rows, gauges, app caps, trays and the main switch.
import {call} from './api.js'
import icons from './icons.js'
import {morph} from './morph.js'
import {buzz, h, knob, led, picture, spring, still, t, turn} from './ui.js'

export const icon = name => picture(`<svg class="icon" viewBox="0 0 22 22" aria-hidden="true">${icons[name]}</svg>`)

const go = () => picture('<svg class="go" viewBox="0 0 7 12" aria-hidden="true"><path d="m1 1 5 5-5 5"/></svg>')

const x = onclick => h('button', {type: 'button', class: 'x', 'aria-label': t('key.close'), onclick},
  picture('<svg viewBox="0 0 18 18" aria-hidden="true"><path d="m3 3 12 12M15 3 3 15"/></svg>'))

// row: picture, words, value, light. A light always has a word beside it. key
// names the thing, so that a new answer finds the same row again.
export const row = ({before, title, text, value, light, strong, open, key}) =>
  h(open ? 'button' : 'div', {class: 'row', ...(open && {type: 'button', onclick: open}), ...(key && {'data-key': key})},
    typeof before == 'string' ? icon(before) : before,
    h('span', {class: 'words'}, title, text && h('small', {}, text)),
    (value || light != null) && h('span', {class: strong ? 'value strong' : 'value'}, value, light != null && led(light)),
    open && go())

export const only = light => h('span', {class: 'only'}, led(light))

export const list = (...rows) => h('ul', {class: 'list'}, rows.flat(Infinity).filter(Boolean).map(r => h('li', r.dataset.key ? {'data-key': r.dataset.key} : {}, r)))

export const section = (title, ...body) => h('section', {class: 'section', 'data-key': title}, h('h2', {class: 'name'}, title), body)

export const title = (text, light, ...lead) => h('header', {class: 'head'}, h('h1', {tabIndex: -1, 'aria-live': 'polite'}, text),
  lead.length > 0 && h('p', {class: 'lead'}, light != null && led(light), h('span', {}, lead)))

export const none = text => h('p', {class: 'none'}, text)

export const command = text => h('p', {class: 'command'}, h('code', {}, text))

// log shows the last lines of an app or a job. They come when this is on the
// screen, and again only when somebody asks. They can have secrets, so nobody keeps them.
export function log(kind, id) {
  const path = `/api/log?${kind}=${encodeURIComponent(id)}`
  const lines = h('ul', {class: 'log', tabIndex: 0, 'aria-label': t('log')})
  const load = async () => {
    const answer = await call(path), all = answer.data.lines ?? []
    lines.replaceChildren(...(all.length ? all : [answer.ok ? t('log.none') : t('log.fault')]).map(l => h('li', {}, l)))
    lines.scrollTop = lines.scrollHeight
  }
  const e = h('section', {class: 'logs', 'data-key': path}, h('div', {class: 'pair'}, h('h3', {class: 'name'}, t('log')), h('button', {type: 'button', class: 'link', onclick: load}, t('log.again'))), lines)
  e.take = () => {}
  queueMicrotask(() => e.isConnected && load())
  return e
}

// cap is an app: a black part on the metal. The mark has colour when the app is
// on, and is only engraved when it is off. Without a mark it shows the first letter.
export const cap = (name, mark, on, form = '') => h('span', {class: `cap ${on ? '' : 'off'} ${form}`, 'aria-hidden': 'true'},
  mark ? picture(`<svg viewBox="0 0 24 24" aria-hidden="true">${mark}</svg>`) : h('b', {}, [...name][0]?.toUpperCase()))

/* ---------- The gauge: a slot with a fixed screw at zero and a screw that travels ---------- */

const was = new Map() // where the screw of a disk was, so that another screen moves it from there

// gauge shows a part from 0 to 1. null: not known, so the screw rests at zero.
// numbers are the texts below it, from zero to the end.
export function gauge(id, part, numbers) {
  const end = knob(), slot = h('span', {class: 'slot'}, h('span', {class: 'rail'}), knob(), end)
  const e = h('span', {class: 'gauge', 'aria-hidden': 'true'}, slot, h('span', {class: 'ticks'}, Array.from({length: 13}, () => h('i'))),
    numbers && h('span', {class: 'numbers'}, numbers.map((n, i) => n && h('b', {style: `left: calc(13px + (100% - 27px) * ${i / (numbers.length - 1)})`}, n))))
  let at = was.get(id) ?? 0, trip = 0
  const draw = to => {
    at = to
    slot.style.setProperty('--at', to) // the styles find the place, so it is right at each width
    turn(end, to * slot.offsetWidth / 13)
  }
  const go = part => {
    const to = part ?? 0, mine = ++trip
    e.part = part
    e.classList.toggle('dead', part == null)
    was.set(id, to)
    if (to == at) return draw(to)
    spring({from: at, to, k: 46, on: n => mine == trip && draw(n)})
  }
  e.part = part
  e.classList.toggle('dead', part == null)
  draw(at)
  queueMicrotask(() => e.isConnected && go(part))
  e.take = next => {
    if (next.part != e.part) go(next.part)
    if (e.children[2] && next.children[2]) morph(e.children[2], next.children[2])
    else if (e.children[2]) e.children[2].remove()
    else if (next.children[2]) e.append(next.children[2])
  }
  return e
}

/* ---------- The tray comes out like a disk ---------- */

let trays = 0

// tray shows details over the screen. close is what a person does: the key, a
// tap beside it, or a pull down. It has to end with leave().
export function tray(name, top, body, close) {
  const id = `tray${++trays}`
  const handle = h('div', {class: 'handle', 'aria-hidden': 'true'}, h('span', {class: 'slot'}))
  const inside = h('div', {class: 'inside'}, h('div', {class: 'top'}, h('div', {id}, top), x(close)), body)
  const e = h('dialog', {class: 'tray', 'aria-labelledby': id}, handle, inside)
  let left = false
  e.name = name
  // fill shows a new answer.
  e.fill = (top, body, stale) => {
    morph(inside, h('div', {class: 'inside'}, h('div', {class: 'top'}, h('div', {id}, top), x(close)), body))
    e.classList.toggle('stale', stale)
  }
  e.leave = () => {
    if (left) return
    left = true
    // From now on the page below it takes every tap, and has the focus again. It
    // is still there to go down, from the place where a finger left it.
    e.style.transform = getComputedStyle(e).transform
    e.close()
    e.inert = true
    e.setAttribute('open', '')
    void e.offsetHeight
    e.style.transform = ''
    e.classList.replace('out', 'leaves')
    setTimeout(() => e.remove(), still.matches ? 0 : 300)
  }
  e.oncancel = event => {
    event.preventDefault()
    close()
  }
  e.onclose = () => { // some browsers close it at the second Escape
    if (!left) close()
  }
  // No short form here: a handler that gives false also stops the links and keys inside.
  e.onclick = event => {
    if (event.target == e) close()
  }
  let from = null, moved = 0, since = 0
  handle.onpointerdown = event => {
    from = event.clientY
    since = event.timeStamp
    moved = 0
    handle.setPointerCapture(event.pointerId)
    e.classList.add('drag')
  }
  handle.onpointermove = event => {
    if (from == null) return
    moved = event.clientY - from
    e.style.transform = `translateY(${moved < 0 ? moved / 9 : moved}px)`
  }
  handle.onpointerup = handle.onpointercancel = event => {
    if (from == null) return
    from = null
    e.classList.remove('drag')
    e.style.transform = ''
    if (moved > 110 || moved / (event.timeStamp - since) > .6) close()
  }
  document.body.append(e)
  e.showModal()
  void e.offsetHeight // so that it starts below the screen
  e.classList.add('out')
  return e
}

/* ---------- The main switch: a slot with one screw that goes to the place ---------- */

export function nav(places, open) {
  const screw = knob(36), names = {home: t('nav.home'), apps: t('nav.apps'), server: t('nav.server')}
  const keys = places.map(p => h('button', {type: 'button', onclick: () => open(p)}, h('span', {class: 'hole'}, icon(p)), h('span', {class: 'label'}, names[p])))
  const e = h('div', {class: 'switch'}, h('span', {class: 'slot channel', 'aria-hidden': 'true'}, screw), keys)
  let now = -1, at = 0
  const draw = n => {
    at = n
    e.style.setProperty('--at', n)
    turn(screw, n * 4.2)
  }
  const stamp = i => {
    screw.querySelector('.icon')?.remove()
    screw.append(icon(places[i]))
  }
  e.show = place => {
    const i = places.indexOf(place), first = now < 0
    keys.forEach((key, j) => j == i ? key.setAttribute('aria-current', 'page') : key.removeAttribute('aria-current'))
    if (i == now) return
    now = i
    if (first) {
      draw(i)
      return stamp(i)
    }
    screw.querySelector('.icon')?.remove()
    buzz(6)
    spring({from: at, to: i, k: 230, z: .86, on: n => now == i && draw(n)}).then(() => now == i && stamp(i))
  }
  e.style.setProperty('--places', places.length)
  return e
}
