import {at, moment, size} from '../format.js'
import {link, note} from '../form.js'
import {list, row} from '../parts.js'
import {h, t} from '../ui.js'
import {allow, choice, consequence, copyName, explain, heading, key, name, notice, plate, requireBackup} from './parts.js'
import {existingPaper} from './keys.js'
import {layout} from './layout.js'

const stamp = date => moment(date) ? at(moment(date)) : t('store.noReading')
const entry = (title, text, open) => row({title, text, open})

export function members(inv) {
  const known = inv.summary?.members
  if (!known?.length) return inv.disks.filter(d => d.state == 'managed')
  return known.map(m => ({...inv.disks.find(d => d.id == m.id && d.state == 'managed'), ...m, state: 'managed'}))
}

// Membership and the candidate must survive a rescan independently.
// A new disk can legitimately reuse a missing member's display number.
const sameDisk = (a, b) => !!a && !!b && ['id', 'physical', 'label', 'number', 'size', 'partition'].every(k => a[k] === b[k])

function consistent(inv) {
  const all = members(inv), online = all.filter(d => !d.missing)
  const disks = inv.disks.filter(d => d.state == 'managed')
  return inv.summary?.managed && online.length > 0 && online.length == disks.length &&
    new Set(all.map(m => m.id)).size == all.length &&
    new Set(disks.map(d => d.physical)).size == disks.length &&
    disks.every(d => d.id && d.physical && online.some(m => sameDisk(d, m)))
}

export function verifiedMembers(inv) {
  const all = members(inv)
  return consistent(inv) && inv.summary.verified && inv.summary.copies > 0 && inv.summary.copies <= all.length &&
    inv.summary.care?.file != 'failed' && all.every(m => !m.missing)
}

export function sameMembers(before, after) {
  const old = members(before), current = members(after)
  return consistent(before) && consistent(after) && old.length == current.length &&
    before.summary.copies == after.summary.copies && before.summary.verified == after.summary.verified &&
    old.every(d => current.some(m => !!m.missing == !!d.missing && sameDisk(m, d)))
}

function spare(inv, disk) {
  return disk.id && disk.physical && disk.label && disk.size > 0 &&
    !members(inv).some(m => m.id == disk.id || m.physical == disk.physical || m.label == disk.label)
}

export function checkedSpare(inv, disk) {
  const match = inv.disks.find(d => d.id == disk.id)
  return sameDisk(disk, match) && match.state == 'blank' && spare(inv, match) ? match : null
}

function sourceNote(d) {
  return d.missing ? t('store.gone', {name: name(d)}) : t('store.liveSource', {name: name(d)})
}

export function labels(inv, source) {
  return list(members(inv).map(d => row({
    title: t(d.id == source ? 'store.replace' : 'store.leave', {name: name(d)}),
    text: d.id == source ? sourceNote(d) : d.size ? size(d.size) : null, light: d.missing ? 'bad' : '',
  })))
}

function replacement(v, action, source) {
  const replace = action == 'replace', header = t(`store.action.${action}`), original = v.inv
  const currentSet = async () => {
    const now = await v.read()
    if (!now) return
    if (now.job && !['failed', 'complete'].includes(now.job.phase)) return v.scan()
    if (!allow(v, action) || !sameMembers(original, now) || !source?.missing && !verifiedMembers(now)) return v.fail('stale')
    return now
  }
  const after = async () => {
    const now = await currentSet()
    if (!now) return
    const inspectable = d => d.state == 'unknown' && d.reason == 'inspect' && allow(v, 'preview')
    const candidates = now.disks.filter(d => (d.state == 'blank' || inspectable(d)) && spare(now, d))
    const inspect = async d => {
      const answer = await v.request('preview', {revision: now.revision, ids: [d.id]})
      if (!answer) return
      if (answer.data.format != 'blank') return v.fail('unrecognized')
      // The preview can change only this disk's eligibility. Never fall
      // through to a different spare or accept a disk that joined the set.
      const fresh = await currentSet()
      if (!fresh) return
      const target = checkedSpare(fresh, d)
      if (!target || now.bootID != fresh.bootID) return v.fail('stale')
      pick(target)
    }
    const pick = d => {
      const smaller = source?.size && d.size < source.size
      const current = v.inv.summary.copies, count = members(v.inv).length + 1
      let copies = count == 2 ? 2 : current
      v.show(smaller ? t('store.small') : t('store.match', {name: name(d)}), t('store.compareLabel'), labels(v.inv, source?.id),
        [plate([d]), !replace && [heading(t('store.how')), [1, 2, 3].filter(n => n >= current && n <= count).map(n =>
          choice(copyName(n), {type: 'radio', name: 'copies', value: n, checked: n == copies, onchange: () => { copies = n }}, consequence(n)))],
          smaller ? notice(t('store.needSize', {size: size(source.size)}), 'bad')
          : requireBackup(key(t('store.review'), () => v.plan(action, [d], replace ? {source: source.id} : {copies}))),
        link(t('store.mismatchLabel'), () => v.fail('stale'))], after)
    }
    v.show(t('store.found'), t('store.compareLabel'), labels(now, source?.id), [
      candidates.length ? list(candidates.map(d => inspectable(d)
        ? entry(t('store.inspectSpare', {name: name(d)}), t('store.inspectHint'), () => inspect(d))
        : entry(name(d), size(d.size), () => pick(d)))) : notice(t('store.spare')),
      link(t('store.recheck'), after),
    ])
  }
  v.show(header, t('store.compareLabel'), labels(v.inv, source?.id), [
    heading(t('store.hardware')),
    replace && !source.missing && original.summary.copies == 1 && notice(t('store.onlyCopy'), 'bad'),
    h('ol', {class: 'how'},
      h('li', {}, t('store.backup')), h('li', {}, t('store.power')),
      h('li', {}, source?.missing ? t('store.survivors') : t('store.keepConnected')),
      h('li', {}, t('store.attach'))),
    notice(t('store.retire')), key(t('store.detect'), after),
  ])
}

function result(v, all) {
  const c = v.inv.summary?.care
  if (!c) return []
  const member = all.find(d => d.number == c.member)
  const header = ['complete', 'running', 'deferred', 'failed'].includes(c.state) ? t(`store.care.${c.state}`) : t('store.noReading')
  return [list(entry(header, stamp(c.at))),
    c.problem && notice([member && name(member), explain(c.problem)].filter(Boolean).join(' · '), c.state == 'failed' ? 'bad' : 'warn'),
    c.file == 'complete' && !!c.repaired && notice(t('store.repaired', {n: c.repaired})),
    list(c.self && entry(t('store.self'), [t(`store.self.${c.self}`), stamp(c.selfAt)].join(' · ')),
      c.recovery && entry(t('store.keyCheck'), [t(`store.recovery.${c.recovery}`), stamp(c.keyAt)].join(' · ')))]
}

export function care(v) {
  const {summary: s} = v.inv, all = members(v.inv), online = all.filter(d => !d.missing), missing = all.filter(d => d.missing)
  if (!s?.managed && !all.length) return []
  const known = verifiedMembers(v.inv) && !!s.copies
  const item = (action, open, enabled = true, text) => {
    const title = t(`store.action.${action}`)
    return (['testpaper', 'reveal'].includes(action) || allow(v, action)) && enabled ? entry(title, text, open || (() => v.plan(action, online)))
      : entry(title, t('store.unavailable'))
  }
  const targets = missing.length ? missing : all
  const choose = () => v.show(t('store.action.replace'), t('store.compareLabel'), plate(all), [
    list(targets.map(d => entry(t('store.replace', {name: name(d)}), sourceNote(d), () => replacement(v, 'replace', d)))),
    notice(t('store.retire')),
  ])
  const rebuild = () => v.show(t('store.action.rebuild'), t('store.rebuildHint'), labels(v.inv, missing[0].id),
    requireBackup(key(t('store.review'), () => v.plan('rebuild', online, {source: missing[0].id, copies: s.copies}))), v.scan, 'warn')
  return [
    heading(t('store.settings')),
    missing.map(d => notice(t('store.gone', {name: name(d)}), 'bad')),
    known ? note(t('store.available', {layout: copyName(s.copies), size: size(s.free)})) : notice(t('store.incomplete')),
    list(item('convert', () => layout(v, online, 'convert', v.scan), known),
      item('add', () => replacement(v, 'add'), known), item('replace', choose, known || missing.length == 1 && consistent(v.inv)),
      missing.length > 0 && item('rebuild', rebuild, missing.length == 1 && s?.copies > 1 && online.length >= s.copies)),
    heading(t('store.care')), result(v, all), list(
      item('check', null, !!online.length && !missing.length, t('store.checkHint')),
      entry(t('store.automatic'), stamp(s?.lastCheck)), entry(t('store.manualCheck'), stamp(s?.lastManualCheck))),
    heading(t('store.access')),
    s?.paper && known && v.now() - moment(s.lastManualCheck) >= 30 * 86400000 && note(t('store.reminder')),
    list(
      item('testpaper', () => existingPaper(v, 'testpaper', online), s?.paper && known),
      item('reveal', () => existingPaper(v, 'reveal', online), s?.paper && known),
      item('passphrase', null, known), item('recovery', null, known)),
    note(t('store.retire')),
  ]
}

export function migration(v, source) {
  const spare = v.inv.disks.filter(d => d.state == 'blank' && d.physical != source.physical)
  const review = () => v.show(t('store.action.migrate'), t('store.move'), plate([source]), [
    heading(t('store.spare')), list(spare.map(d => entry(name(d), size(d.size), () => layout(v, [d], 'migrate', review, {source: source.id})))),
  ])
  return allow(v, 'migrate') && spare.length ? link(t('store.action.migrate'), review) : note(t('store.moveLimit'))
}

export function restore(v, disks, summary) {
  if (!allow(v, 'restore') || !summary?.owner || !moment(summary.at) || summary.members != disks.length) return
  return link(t('store.action.restore'), () => v.show(t('store.restoreTitle'), t('store.restoreHint'), plate(disks), [
    list(entry(t('store.owner'), h('bdi', {}, summary.owner)), entry(t('store.copy'), stamp(summary.at)),
      entry(t('store.local'), h('bdi', {}, v.panel.person.name))),
    note(t('store.localHint')), key(t('store.review'), () => v.plan('restore', disks, {}, {summary})),
  ]))
}
