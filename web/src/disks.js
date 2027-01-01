// The plate with one gauge for each disk, the screen Disks, and the details of a disk.
import {call} from './api.js'
import {about, blind, box, detail, faults, headline} from './findings.js'
import {form, link, note, problem} from './form.js'
import {moment, on, size, whole} from './format.js'
import {gauge, list, none, only, row, section} from './parts.js'
import {h, led, t} from './ui.js'

/* ---------- Which disk is what ---------- */

const storagesOf = (server, disk) => (server.facts.storages.values ?? []).filter(s => s.disks?.includes(disk.id) || disk.in?.includes(s.id))

// storageOf gives the storage that counts: the one with the files of the owner.
const storageOf = (server, disk) => storagesOf(server, disk).sort((a, b) => a.system - b.system)[0]

// every gives the disks that are here and those that should be here.
function every(server) {
  const gone = server.findings.filter(f => f.key == 'disk.gone').map(f => ({id: f.about.slice(5), name: f.values.disk, serial: f.values.serial, size: +f.values.size || 0, in: f.in, gone: true}))
  return [...server.facts.disks.values ?? [], ...gone].sort((a, b) => a.name.localeCompare(b.name, t('locale'), {numeric: true}))
}

const isSystem = (server, d) => storageOf(server, d)?.system || d.kind == 'card' && !storageOf(server, d)

// A guest is a disk on USB or a memory card that may go at any time.
const isGuest = (server, d) => d.outside && !storageOf(server, d)?.fixed && !storageOf(server, d)?.system

const hasUnknownContents = (server, d) => !d.gone && !d.locked && !storageOf(server, d)

// shown gives the disks with the files of the owner. If there is only the disk of
// the system, it gives that one.
function shown(server) {
  const own = every(server).filter(d => !isGuest(server, d) && !(hasUnknownContents(server, d) && d.kind != 'card')), files = own.filter(d => !isSystem(server, d))
  return files.length ? files : own
}

const holds = (disks, s) => disks.some(d => s.disks?.includes(d.id) || d.in?.includes(s.id))

// dataStorages gives the storages of the disks on the plate, so the words fit the gauges.
export function dataStorages(server) {
  const disks = shown(server)
  return (server.facts.storages.values ?? []).filter(s => holds(disks, s))
}

/* ---------- What we may say about them ---------- */

// Memory on a card does not say how it is.
const silent = d => d.kind == 'card' || d.kind == 'sd'

// healthOf gives the values of a disk. It says why there are none, so that old
// values never look good.
function healthOf(server, disk) {
  const {problem, values} = server.facts.health, h = values?.[disk.id]
  if (problem == 'reading' && !silent(disk)) return {missing: t('disk.reading')}
  if (h?.problem || blind(server, 'healths') && !silent(disk)) return {missing: t('disk.unread')}
  return h ?? {missing: ''}
}

// healthy says that each disk with such values was read and is good.
export const healthy = server => {
  const all = (server.facts.disks.values ?? []).filter(d => !silent(d)).map(d => healthOf(server, d))
  return all.length > 0 && all.every(h => h.missing == null && !h.asleep && !h.failing && !h.bad) && !faults(server, 'disks').length
}

// state is what the plate says beside the name of a disk.
function state(server, disk) {
  if (disk.gone) return ['bad', t('disk.away')]
  if (disk.locked) return ['', t('disk.locked')]
  const health = healthOf(server, disk), worst = about(server, 'disk', disk.id)[0]?.light
  if (health.missing != null) return [worst ?? '', health.missing]
  if (health.asleep) return [worst ?? (moment(health.read) ? 'ok' : ''), t('disk.sleeps')]
  if (!health.temp && health.failing) return ['bad', t('disk.fails')]
  if (!health.temp && health.bad) return ['warn', t('disk.bad', {n: health.bad})]
  return [worst ?? 'ok', health.temp ? t('disk.temp', {n: health.temp}) : t('disk.good')]
}

// These findings make it uncertain how many copies there are now.
const unsure = ['disk.gone', 'raid.missing', 'storage.readonly', 'disk.failing', 'raid.copying']

// copies says how many disks can stop, or nothing while a finding makes it uncertain.
export function copies(server, s) {
  if (server.findings.some(f => unsure.includes(f.key) && f.in.includes(s.id))) return ''
  if (s.spare < 0) return t('copies.unknown')
  if (s.spare == 0) return s.want > 1 ? t('copies.one.many') : t('copies.one')
  if (s.spare == 1) return s.want == 2 ? t('copies.both') : t('copies.any')
  return t('copies.two')
}

// A RAID 5 or 6 has no copies: each file lies on all disks, with some spare parts.
function layout(s) {
  if (s.spare < 0 || s.lost) return t('layout.unknown')
  if (s.layers?.some(l => /raid ?[56]/i.test(l))) return t('layout.spread', {n: s.want})
  return t(`layout.${Math.min(s.spare, 3)}`)
}

export const space = s => s.problem ? t('space.unknown') : [h('b', {}, t('space.used', {size: size(s.used)})), t('space.free', {size: size(s.free)})]

/* ---------- The plate ---------- */

function numbers(bytes) {
  const unit = bytes >= 999.5e9 ? [1e12, 'TB'] : [1e9, 'GB'], end = bytes / unit[0], all = end >= 9.95 || Math.abs(end - Math.round(end)) < .06 ? Math.round(end) : +end.toFixed(1)
  const parts = [0, 1, 2, 3].map(i => all * i / 4)
  return [...(parts.every(p => Number.isInteger(p * (all > 10 ? 1 : 2))) ? parts.map(String) : ['0', '', '', '']), `${all} ${unit[1]}`]
}

// plate has one gauge for each disk. Without open nobody can tap it.
export function plate(server, open, disks = shown(server)) {
  const last = d => numbers(d.size).at(-1), same = disks.every(d => last(d) == last(disks[0]))
  return h('div', {class: `plate ${disks.length > 2 ? 'many' : ''}`}, disks.map((d, i) => {
    const s = storageOf(server, d), [light, text] = state(server, d)
    const full = d.gone || d.locked || !s || !(s.used + s.free) ? null : s.used / (s.used + s.free)
    return h(open ? 'button' : 'div', {class: 'bay', 'data-key': d.id, ...(open && {type: 'button', onclick: () => open(d)})},
      h('span', {class: 'line'}, d.name, text && h('span', {class: 'value strong'}, text, led(light))),
      gauge(d.id, full, (!same || i == disks.length - 1) && d.size ? numbers(d.size) : null))
  }))
}

/* ---------- The details of a disk ---------- */

const kind = d => d.gone ? t('kind.gone') : t(`kind.${d.kind}`)

function healthRows(server, d) {
  const v = healthOf(server, d)
  if (v.missing === '' || d.gone) return []
  if (v.missing) return [row({key: 'health', before: 'health', title: t('disk.health'), value: v.missing, light: '', strong: true})]
  const read = moment(v.read) // it says nothing now, and this is what it said then
  const [light, words] = v.failing ? ['bad', t('disk.fails')] : v.bad ? ['warn', t('disk.bad', {n: v.bad})] : v.asleep && !read ? ['', t('disk.notread')] : ['ok', t('disk.good')]
  return [
    row({key: 'health', before: 'health', title: t('disk.health'), text: read ? t('disk.read', {date: on(read)}) : null, value: words, light, strong: true}),
    v.asleep && row({key: 'sleep', before: 'disk', title: t('disk.sleeping'), text: t('disk.sleeping.text')}),
    v.temp > 0 && row({key: 'temp', before: 'disk', title: t('disk.temperature'), text: v.tempLimit > 0 ? t('disk.limit', {n: v.tempLimit}) : null, value: t('disk.temp', {n: v.temp}), strong: true}),
    v.hours > 0 && row({key: 'hours', before: 'clock', title: t('disk.hours'), value: t('disk.hours.n', {n: whole(v.hours)}), strong: true}),
  ]
}

// forget ends the search for a disk or a storage. It asks one time. done comes after it.
function forget(id, name, panel, done) {
  const e = h('div', {'data-key': `forget ${id}`}), ask = () => e.replaceChildren(row({before: 'x', title: t('disk.forget'), text: t('disk.forget.text'), open: sure}))
  const send = async () => {
    const answer = await call('/api/known/forget', {id})
    if (answer.data.error == 'still_here') return {text: t('disk.forget.here')}
    if (!answer.ok && answer.data.error != 'not_found') return problem(answer)
    await panel.ask(true)
    done?.()
  }
  const sure = () => {
    e.replaceChildren(form(t('disk.forget.key'), [note(t('disk.forget.sure', {name}))], send, [link(t('disk.forget.no'), () => {
      ask()
      e.querySelector('button').focus()
    })]))
    e.querySelector('button').focus()
  }
  e.take = () => {}
  ask()
  return e
}

export function diskDetails(server, id, panel) {
  if (blind(server, 'disks')) return [[h('h2', {}, t('kind.gone'))], none(t('unseen.text', {what: t('what.disks')}))]
  const d = every(server).find(d => d.id == id)
  if (!d) return [[h('h2', {}, t('kind.gone'))], none(t('tray.gone'))]
  const s = storageOf(server, d)
  return [
    [h('h2', {}, d.name), h('p', {class: 'lead'}, d.gone ? t('disk.gone.lead') : [kind(d), d.size && size(d.size)].filter(Boolean).join(', '))],
    about(server, 'disk', id).map(f => box(f, server.now)),
    d.gone && h('ol', {class: 'how'}, h('li', {}, t('disk.find.1')), h('li', {}, t('disk.find.2', {serial: d.serial || d.name})), h('li', {}, t('disk.find.3'))),
    list(
      healthRows(server, d),
      s && !d.gone && row({key: 'part', before: 'copies', title: t('disk.part'), value: s.name, strong: true}),
      d.model && row({key: 'model', before: 'chip', title: t('disk.model'), value: d.model, strong: true}),
      d.serial && row({key: 'serial', before: 'log', title: t('disk.serial'), text: t('disk.serial.text'), value: d.serial, strong: true}),
      d.gone && forget(id, d.name, panel, panel.close)),
  ]
}

/* ---------- The screen Disks ---------- */

const work = s => s.work && row({key: 'work', before: s.work == 'copy' ? 'copies' : 'shield', title: t(`work.${s.work}`), text: t('work.text'), value: t('percent', {n: Math.floor(s.done * 100)}), light: s.work == 'copy' ? 'warn wait' : 'ok wait', strong: true})

export function disksScreen(server, open, panel) {
  if (blind(server, 'disks')) return none(t('unseen.text', {what: t('what.disks')}))
  const {disks, storages} = server.facts, tap = d => open('server', 'disks', d.id), all = every(server), data = dataStorages(server)
  const line = f => row({key: `${f.key} ${f.about}`, before: only(f.light), title: headline(f), text: detail(f, server.now)})
  const locked = all.filter(d => d.locked), gone = all.filter(d => d.gone && !storageOf(server, d))
  const lostOnes = server.findings.filter(f => f.key == 'storage.gone')
  const one = s => {
    const words = copies(server, s)
    return h('section', {class: 'storage', 'data-key': s.id},
      h('div', {class: 'pair'}, h('h2', {class: 'name'}, data.length > 1 ? s.name : layout(s)), h('span', {class: 'tech'}, s.layers?.join(', '))),
      plate(server, tap, all.filter(d => holds([d], s))),
      h('p', {class: 'caption'}, space(s), h('small', {}, words)),
      list(server.findings.filter(f => f.in.includes(s.id)).map(line), work(s)))
  }
  // These are not on a plate: the system, a stick, and a disk without a known storage volume.
  const other = [
    ...(storages.values ?? []).filter(s => !data.includes(s)).map(s => {
      const d = all.find(d => holds([d], s)), text = s.problem ? t('space.unknown') : t('space.of', {used: size(s.used), all: size(s.used + s.free)})
      return row({key: s.id, before: s.system ? 'server' : 'disk', title: s.name, text: d && d.name != s.name ? `${d.name}, ${text}` : text, open: d && (() => tap(d))})
    }),
    ...all.filter(d => hasUnknownContents(server, d) && d.kind != 'card').map(d => row({key: d.id, before: 'disk', title: d.name, text: t('disk.unknownContents', {size: size(d.size)}), open: () => tap(d)})),
  ]
  return [
    lostOnes.map(f => h('section', {class: 'storage', 'data-key': f.about}, box(f, server.now), list(forget(f.about.slice(8), f.values.storage, panel)))),
    gone.length > 0 && h('div', {class: 'storage', 'data-key': 'gone'}, plate(server, tap, gone)),
    data.length > 0 && h('div', {class: 'columns', 'data-key': 'data'}, data.map(one)),
    locked.length > 0 && section(t('disks.locked'), list(locked.map(d => row({key: d.id, before: 'lock', title: d.name, text: size(d.size), value: t('disk.locked'), light: '', open: () => tap(d)})))),
    other.length > 0 && section(t('disks.other'), list(other)),
    link(t('store.open'), () => open('server', 'storage')),
  ]
}
