// Apps and virtual machines: what runs, how much memory it uses, and the last lines of the log.
import {about, blind, box} from './findings.js'
import {long, memory, moment} from './format.js'
import {markOf, nice} from './marks.js'
import {cap, command, icon, list, log, none, row, section} from './parts.js'
import {h, led, t} from './ui.js'

const lights = {on: 'ok', off: '', starting: 'warn wait', failing: 'warn', stopped: 'warn', sick: 'warn'}

const isMachine = a => a.on != null
const stateOf = a => isMachine(a) ? a.on ? 'on' : 'off' : a.state
const nameOf = a => isMachine(a) ? a.name : nice(a.name)
const capOf = (a, form) => cap(nameOf(a), markOf(a), stateOf(a) != 'off', form)
const memoryOf = a => a.memory > 0 && t('memory.of', {size: memory(a.memory)})

// address: an app has the name in the address bar with another port.
const address = a => !isMachine(a) && a.state != 'off' && a.ports?.length == 1 ? `http://${location.hostname}:${a.ports[0]}` : null

// caps are the apps on Home. A tap opens the app, or its details.
export const caps = (server, open) => h('ul', {class: 'caps'}, server.facts.apps.values.map(a => {
  const good = ['on', 'off'].includes(a.state), to = good && address(a)
  const inside = [capOf(a), h('span', {}, nameOf(a)), a.state != 'on' && h('small', {}, !good && led(lights[a.state]), t(`app.${a.state}.short`))]
  return h('li', {'data-key': a.id}, to ? h('a', {class: 'app', href: to, target: '_blank', rel: 'noopener'}, inside) : h('button', {type: 'button', class: 'app', onclick: () => open(a)}, inside))
}))

const pieces = 24 // the bar has no place for more

// bar shows who uses the memory: one piece for each app, then Debian and the rest.
function bar(server) {
  const {memory: m, apps, machines} = server.facts
  if (blind(server, 'memory') || !m.values?.total) return null
  const users = [...apps.values ?? [], ...machines.values ?? []].filter(u => u.memory > 0).sort((a, b) => b.memory - a.memory)
  const known = users.reduce((sum, u) => sum + u.memory, 0), rest = Math.max(0, m.values.used - known), all = Math.max(m.values.total, known)
  const small = users.slice(pieces).reduce((sum, u) => sum + u.memory, 0)
  const piece = (name, bytes, kind = '') => h('i', {class: kind, title: `${name}, ${memory(bytes)}`, style: `width: ${bytes / all * 100}%`})
  return h('section', {class: 'memory', 'data-key': 'memory'},
    h('div', {class: 'pair'}, h('h2', {class: 'name'}, t('memory')), h('span', {class: 'small'}, t('memory.used', {used: memory(m.values.used), total: memory(m.values.total)}))),
    h('div', {class: 'slot', 'aria-hidden': 'true'}, users.slice(0, pieces).map(u => piece(nameOf(u), u.memory)), small > 0 && piece(t('memory.small'), small), piece(t('memory.rest'), rest, 'rest')))
}

function line(a) {
  const state = stateOf(a)
  return state == 'off' ? null : state == 'on' ? memoryOf(a) : t(`app.${state}.line`, {n: a.tries})
}

/* ---------- The details ---------- */

function find(server, id, machine) {
  const {apps, machines} = server.facts
  return machine ? machines.values?.find(m => m.name == id) : apps.values?.find(a => a.id == id)
}

// appDetails gives the top and the rest, for the tray and for the side of the apps.
export function appDetails(server, id, machine = false) {
  const group = machine ? 'machines' : 'apps', a = find(server, id, machine)
  if (blind(server, group)) return [[h('h2', {}, nice(id))], none(t('unseen.text', {what: machine ? t('what.machines') : t('what.apps')}))]
  if (!a) return [[h('h2', {}, nice(id))], none(t('tray.gone'))]
  const to = address(a), state = stateOf(a), since = moment(a.since), ports = a.ports ?? []
  return [
    h('div', {class: 'who'}, capOf(a, 'large'), h('div', {}, h('h2', {}, nameOf(a)), h('p', {class: 'small'}, machine ? t('machine') : a.image))),
    !machine && about(server, 'app', id).map(f => box(f, server.now)),
    to && h('div', {class: 'keys', 'data-key': 'open'}, h('a', {class: 'key', href: to, target: '_blank', rel: 'noopener'}, icon('open'), t('app.open', {app: nameOf(a)}))),
    list(
      row({key: 'state', before: 'health', title: t('app.state'), text: since && t('app.since', {time: long(server.now - since)}), value: t(`app.${state}`), light: lights[state], strong: true}),
      a.memory > 0 && row({key: 'memory', before: 'chip', title: t('memory'), value: memory(a.memory), strong: true}),
      ports.length > 0 && row({key: 'ports', before: 'net', title: t('app.ports', {n: ports.length}), text: ports.length > 1 ? t('app.ports.text') : null, value: ports.slice(0, 4).join(', ') + (ports.length > 4 ? ' …' : ''), strong: true}),
      a.containers?.length > 1 && row({key: 'parts', before: 'copies', title: t('app.containers'), text: a.containers.join(', '), value: String(a.containers.length), strong: true})),
    !machine && log('app', id),
  ]
}

/* ---------- The screen ---------- */

// says why there are no apps to see, or nothing.
function reason(server) {
  const {apps} = server.facts
  if (blind(server, 'apps')) return none(t('home.unread'))
  if (apps.problem == 'reading') return none(t('disk.reading'))
  if (apps.problem == 'absent') return none(t('apps.absent'))
  if (apps.problem == 'off') return [h('p', {class: 'lead'}, led('warn'), h('span', {}, t('apps.off.text'))), h('p', {class: 'gap'}, t('command.start')), command(t('apps.off.command'))]
  if (!apps.values?.length) return none(t('apps.none'))
}

// appsScreen has a list on a phone. On a computer it has tiles, and beside them
// the details of the one with the ID picked.
export function appsScreen(server, open, wide, picked, machine) {
  const {apps, machines} = server.facts, why = reason(server)
  const all = why ? [] : [...apps.values].sort((a, b) => b.memory - a.memory), others = blind(server, 'machines') ? null : machines.values ?? []
  const machinesWith = show => others?.length != 0 && section(t('machines'), others ? show(others) : none(t('home.unread')))
  const tap = a => isMachine(a) ? open('apps', 'machine', a.name) : open('apps', a.id), keyOf = a => isMachine(a) ? `machine ${a.name}` : a.id
  if (!wide) {
    const rows = apps => list(apps.map(a => row({key: keyOf(a), before: capOf(a, 'small'), title: nameOf(a), text: line(a), value: t(`app.${stateOf(a)}.short`), light: lights[stateOf(a)], open: () => tap(a)})))
    return [bar(server), why, all.length > 0 && rows(all), machinesWith(rows)]
  }
  const first = all[0] ?? others?.[0]
  if (!picked && first) [picked, machine] = isMachine(first) ? [first.name, true] : [first.id, false]
  const tiles = apps => h('div', {class: 'tiles'}, apps.map(a => {
    const state = stateOf(a)
    return h('button', {type: 'button', class: 'tile', 'data-key': keyOf(a), 'aria-pressed': isMachine(a) == machine && (machine ? a.name : a.id) == picked, onclick: () => tap(a)},
      capOf(a, 'large'), h('span', {class: 'tn'}, nameOf(a)), h('span', {class: 'ts'}, t(`app.${state}.short`), led(lights[state])))
  }))
  return h('div', {class: 'two'},
    h('div', {class: 'left'}, h('h1', {tabIndex: -1}, t('nav.apps')), bar(server), why, all.length > 0 && tiles(all), machinesWith(tiles)),
    picked && h('aside', {class: 'inspect', 'data-key': `${machine} ${picked}`, 'aria-label': t('app.details')}, appDetails(server, picked, machine)))
}
