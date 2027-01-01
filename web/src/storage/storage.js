// This module loads on the owner's storage route. Only the job ID survives a
// lost response in this tab. A new page asks the server for its latest job.
import {call} from '../api.js'
import {back, link, note} from '../form.js'
import {at, moment} from '../format.js'
import {list, row, title} from '../parts.js'
import {assertion} from '../phone.js'
import {h, mark, t} from '../ui.js'
import {care, checkedSpare, labels, members, migration, restore, sameMembers, verifiedMembers} from './change.js'
import {credentials, currentPass, panelPassword, privateForm, resumeCredentials} from './keys.js'
import {chooseDisks, slide} from './layout.js'
import {allow, choice, consequence, copyName, explain, heading, ids, key, name, notice, plate} from './parts.js'

document.head.append(h('link', {rel: 'stylesheet', href: new URL('./storage.css', import.meta.url).href}))

const endpoint = '/api/storage'
const waiting = job => ['planned', 'confirmed', 'running', 'verifying'].includes(job.phase)
const blocked = job => job && !['complete', 'failed'].includes(job.phase)
const interruptedFormat = r => r.phase == 'needs_review' && r.action == 'create' && r.step == 'format'
const interruptedKey = r => r?.phase == 'needs_review' && ['passphrase', 'recovery'].includes(r.action)
const resumable = (inv, r) => interruptedKey(r) && inv.job?.id == r.id && inv.job.action == r.action &&
  inv.job.phase == r.phase && verifiedMembers(inv)
const erase = action => ['create', 'add', 'replace', 'migrate'].includes(action)
const risky = action => !['keep', 'check', 'restore'].includes(action)
const safe = (text, fallback) => text.startsWith('store.') ? fallback : text
const phase = job => safe(t(`store.phase.${job.phase}`), t('store.phase.needs_review'))
const operation = job => safe(t(`store.action.${job.action}`), t('store.open'))
const recheck = v => link(t('store.recheck'), v.scan)
const privateNames = files => files.map(f => h('bdi', {}, f.name))

// A step always belongs to one screen. Invalidate late answers before a
// navigation, a sign-out, a timeout, a lost connection, or a hidden page.
export function start(panel, slot, state) {
  const v = {panel, now: () => state.server.now + state.age, request, read, scan, show, fail, expire, plan, review}
  const events = new AbortController(), options = {signal: events.signal}
  const here = () => slot.isConnected && panel.active() && !events.signal.aborted
  let page = 0, busy = false, offline = false, timer, expires, jobID, last

  function clear() {
    ++page
    clearTimeout(timer)
    busy = false
    slot.removeAttribute('aria-busy')
    for (const input of slot.querySelectorAll('input')) input.value = ''
    for (const group of slot.querySelectorAll('.paper b')) group.textContent = ''
  }
  function drop() {
    clear()
    clearTimeout(expires)
    const d = v.draft
    if (!d) return
    v.draft = null
    d.password = d.secret = d.next = d.token = ''
    if (!d.sent && !d.resume) call(endpoint + '/cancel', {id: d.id})
  }
  function expire(ms) {
    clearTimeout(expires)
    expires = setTimeout(() => here() && fail('expired'), Math.min(ms, 900000))
  }
  function leave() {
    drop()
    if (history.state?.in) panel.close()
    else panel.go('server', 'disks')
  }
  function show(head, lead, facts, actions, previous = scan, light = '') {
    if (!here()) return
    clear()
    const top = h('div', {class: 'identity'}, mark(), back(previous || leave))
    const body = h('section', {class: 'status'}, title(head, light, lead), facts)
    const controls = h('section', {class: 'action', 'aria-label': t('store.actions')}, actions,
      previous && link(t('store.cancel'), scan))
    slot.replaceChildren(h('div', {class: 'unlock'}, top, body, controls))
    document.title = head + ' | KnurlOS'
    body.querySelector('h1').focus({preventScroll: true})
    scrollTo(0, 0)
  }
  function fail(code) {
    drop()
    show(t('store.stoppedTitle'), explain(code), null, [recheck(v), link(t('store.return'), leave)], null, 'warn')
  }
  function lost() {
    drop()
    offline = true
    show(t('offline.title'), jobID ? t('store.uncertainJob') : t('store.lostReview'),
      last && h('div', {class: 'stale'}, note(t('store.last', {time: at(moment(last.at))})), note(phase(last))),
      key(t('store.reconnect'), reconnect), null, 'warn')
  }
  async function reconnect() {
    if (!here() || document.hidden) return
    if (!await panel.ask(true) || !here()) return
    offline = false
    if (jobID) progress()
    else scan()
  }
  async function request(path, body, handled = []) {
    if (busy || !here()) return
    if (state.unreachable || state.mode != 'good' || !navigator.onLine) return lost()
    busy = true
    const start = page
    slot.setAttribute('aria-busy', 'true')
    const slow = ['preview', 'testpaper', 'reveal'].includes(path) || path == 'recheck' && body.inspect
    const answer = await call(path ? endpoint + '/' + path : endpoint, body, slow ? 65000 : undefined)
    if (start != page || !here()) {
      if (path == 'plan' && answer.ok) call(endpoint + '/cancel', {id: answer.data.id})
      return
    }
    busy = false
    slot.removeAttribute('aria-busy')
    if (answer.status == 401 || answer.data.error == 'not_owner') return panel.out()
    if (answer.ok || handled.includes(answer.data.error)) return answer
    if (['confirm', 'resume'].includes(path) && (!answer.status || answer.status >= 500)) {
      drop()
      progress()
      return
    }
    if (!answer.status || path.startsWith('jobs/') && answer.status >= 500) return lost()
    if (path == 'confirm') jobID = null
    fail(answer.status == 429 ? 'wait' : answer.data.error)
  }
  async function read() {
    const answer = await request('')
    if (!answer) return
    const inv = answer.data
    if (!inv.revision) return fail('helper_down')
    inv.disks ??= []
    v.inv = inv
    return inv
  }
  async function scan() {
    drop()
    jobID = last = null
    show(t('store.open'), t('store.reading'), null, null, null)
    const inv = await read()
    if (!inv) return
    if (blocked(inv.job)) return job(inv.job)
    inventory(v, leave, job)
  }

  async function plan(action, disks, options = {}, details = {}) {
    if (!allow(v, action)) return fail('unsupported')
    const intent = {action, revision: v.inv.revision, ids: ids(disks), ...options}
    const answer = await request('plan', intent)
    if (!answer) return
    const d = v.draft = {...answer.data, ...details}
    const deadline = moment(d.expires) - state.server.now - state.age
    const same = (a, b) => JSON.stringify(a ?? []) == JSON.stringify(b ?? [])
    if (!d.id || deadline <= 0 || d.intent?.action != action || d.intent.revision != intent.revision ||
        d.intent.source != intent.source || d.intent.copies != intent.copies || !same(d.intent.ids, intent.ids) ||
        !same(d.intent.folders, intent.folders) || !same(ids(d.disks ?? []), intent.ids) ||
        disks.some((disk, i) => ['physical', 'label', 'size', 'number', 'partition', 'state', 'format'].some(k => disk[k] != d.disks[i][k]))) return fail('stale')
    expire(deadline)
    if (action == 'check' || action == 'keep' && disks.every(d => d.state != 'encrypted') || action == 'convert') review()
    else credentials(v)
  }
  function review(final = false) {
    const d = v.draft, action = d.intent.action
    const consent = () => confirm(d)
    const button = t(`store.submit.${action}`)
    show(final ? t('store.reviewLabels') : t('store.changes'), t(`store.impact.${action}`), [
      erase(action) && heading(t('store.eraseTargets')), plate(d.disks),
      d.intent.copies && note(copyName(d.intent.copies) + '. ' + consequence(d.intent.copies)),
    ], [
      ...impact(v, d), final ? risky(action) ? slide(button, consent) : key(button, consent) : key(t('store.authorize'), () => authorize(d)),
      !final && d.edit && link(t('store.changeFolders'), () => { drop(); d.edit() }),
    ], scan, risky(action) ? 'warn' : '')
  }
  async function authorize(d, proof = {}) {
    if (d != v.draft) return
    const answer = await request('authorize', {id: d.id, ...proof}, ['owner_required', 'signin_wrong'])
    if (!answer) return
    if (answer.ok && answer.data.token) {
      d.token = answer.data.token
      expire(Math.min(120000, moment(d.expires) - state.server.now - state.age))
      return review(true)
    }
    const sign = privateForm(t('store.authorize'), [panelPassword(v)], ({password}) => authorize(d, {password}))
    const face = async () => {
      const start = await request('passkey', {id: d.id})
      if (!start) return
      try {
        const proof = await assertion(start.data)
        if (sign.isConnected) await authorize(d, {assertion: proof})
      } catch { if (sign.isConnected) sign.fail({text: t('face.fault')}) }
    }
    show(t('store.again'), t('store.separate'), plate(d.disks), [sign, panel.canAdd && link(t('face.key'), face)])
    if (answer.data.error == 'signin_wrong') sign.fail({field: 'password', text: t('error.password_wrong')})
  }
  function finishKey(r) {
    const inv = v.inv, disks = members(inv)
    if (!resumable(inv, r)) return fail('stale')
    resumeCredentials(v, r.action, disks, keys => {
      const d = v.draft = {...keys, id: r.id, revision: inv.revision, resume: r}
      expire(120000)
      const owner = privateForm(t('store.reviewLabels'), [panelPassword(v)], ({password}) => {
        if (d != v.draft) return
        d.password = password
        show(t('store.reviewLabels'), t(`store.impact.${r.action}`), plate(disks), [
          notice(t('store.finishWarning'), 'bad'), notice(t('store.bothPapers')),
          slide(t('store.finishKey'), () => confirm(d)),
        ], scan, 'warn')
      })
      show(t('store.again'), t('store.confirmPassword'), plate(disks), owner)
    })
  }
  async function confirm(d) {
    if (d != v.draft || d.sent || busy) return
    const before = v.inv, now = await read()
    if (!now || d != v.draft) return
    if (before.bootID != now.bootID) return fail('stale')
    if (d.resume) {
      if (now.revision != d.revision || !resumable(now, d.resume) || !sameMembers(before, now)) return fail('stale')
    } else {
      if (blocked(now.job)) {
        drop()
        return job(now.job)
      }
      if (!allow(v, d.intent.action) || now.revision != d.intent.revision) return fail('stale')
      if (['add', 'replace'].includes(d.intent.action) &&
          (!sameMembers(before, now) || !checkedSpare(now, d.disks[0]))) return fail('stale')
    }
    d.sent = true
    jobID = d.id
    clearTimeout(expires)
    show(t('store.phase.confirmed'), t('store.waitJob'), null, null, null)
    const pending = d.resume
      ? request('resume', {id: d.id, revision: d.revision, password: d.password, secret: d.secret, next: d.next, slide: true})
      : request('confirm', {id: d.id, token: d.token, secret: d.secret, next: d.next, slide: risky(d.intent.action)})
    d.password = d.token = d.secret = d.next = ''
    const answer = await pending
    if (!answer) return
    drop()
    if (answer.status != 202 || answer.data.id != jobID) return progress()
    if (interruptedKey(answer.data)) return scan()
    job(answer.data)
  }
  async function progress() {
    if (!jobID || document.hidden || busy || !here()) return
    const answer = await request('jobs/' + encodeURIComponent(jobID), null, ['not_found'])
    if (!answer) return
    if (answer.ok && answer.data.id == jobID && interruptedKey(answer.data)) return scan()
    if (answer.ok && answer.data.id == jobID) job(answer.data)
    else show(t('store.noResult'), t('store.uncertainJob'), null, key(t('unlock.check'), progress), null, 'warn')
  }
  async function recheckJob() {
    if (!jobID || !here() || busy) return
    const answer = await request('recheck', {id: jobID})
    if (!answer) return
    if (answer.data.id !== jobID) return fail('stale')
    if (interruptedKey(answer.data)) return scan()
    job(answer.data)
  }
  // Inspect only on explicit request. A normal progress check never reads
  // candidate media and can never authorize a new format.
  function inspectFormat(r) {
    const owner = privateForm(t('store.inspectOnly'), [panelPassword(v)], async ({password}) => {
      if (r.id != jobID || !interruptedFormat(r)) return fail('stale')
      const answer = await request('recheck', {id: r.id, inspect: true, password}, ['signin_wrong'])
      if (!answer) return
      if (!answer.ok) return {field: 'password', text: t('error.password_wrong')}
      const result = answer.data
      if (result?.id !== r.id || result.action !== r.action || result.step !== r.step) return fail('stale')
      if (result.phase == 'needs_review') return job(result, true)
      if (result.phase != 'failed') return fail('stale')
      jobID = last = null
      show(t('store.formatStopped'), t('store.formatUnwritten'), heading(operation(result)), [
        note(t('store.backup')), key(t('store.newReview'), scan),
      ], null, 'warn')
    })
    show(t('store.inspectEmpty'), t('store.firstFormat'), heading(operation(r)), [
      notice(t('store.noErase')), owner,
    ], scan, 'warn')
  }
  function job(r, inspected = false) {
    const update = last?.id == r.id && last.phase == r.phase && last.problem == r.problem
    last = r
    jobID = r.id
    const move = waiting(r), done = r.phase == 'complete'
    const disk = r.member && v.inv?.disks.find(d => d.number == r.member && d.state == 'managed')
    const details = h('div', {class: 'receipt', role: 'status'}, heading(operation(r)),
      !!r.member && note(disk ? name(disk) : t('disk.name', {n: r.member})),
      r.step && note(t('store.step', {step: safe(t(`store.step.${r.step}`), t('store.noReading'))})),
      move && !!r.progress && h('div', {}, h('progress', {max: 100, value: r.progress, 'aria-label': operation(r)}), t('percent', {n: r.progress})),
      !!moment(r.at) && note(t('store.last', {time: at(moment(r.at))})))
    if (update && slot.querySelector('.receipt')) slot.querySelector('.receipt').replaceWith(details)
    else show(phase(r), done ? t('store.verifyResult') : move ? t('store.waitJob') : t('store.interruption'), details, [
      inspected ? notice(t('store.formatBlocked'), 'bad') : r.problem && notice(explain(r.problem), 'bad'),
      !done && ['passphrase', 'recovery'].includes(r.action) && notice(t('store.bothPapers')),
      !done && ['convert', 'replace', 'add', 'rebuild'].includes(r.action) && notice(t('store.incomplete')),
      done && ['create', 'recovery'].includes(r.action) && notice(t('store.both')),
      blocked(r) ? move ? key(t('unlock.check'), progress) : key(t('unlock.again'), recheckJob) : key(t('store.done'), scan),
      interruptedFormat(r) && link(t('store.inspectEmpty'), () => inspectFormat(r)),
      resumable(v.inv, r) && link(t('store.finishKey'), () => finishKey(r)),
      link(t('store.return'), leave),
    ], null, done ? 'ok' : move ? 'warn wait' : 'warn')
    clearTimeout(timer)
    if (move && !document.hidden) timer = setTimeout(progress, 2000)
  }
  const update = next => {
    state = next
    if (state.mode != 'good' || state.unreachable) {
      if (!offline) lost()
    } else if (offline && !document.hidden) {
      offline = false
      if (jobID) progress()
      else scan()
    }
  }
  addEventListener('offline', lost, options)
  addEventListener('online', reconnect, options)
  addEventListener('pagehide', lost, options)
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState == 'hidden') {
      clearTimeout(timer)
      if (v.draft || slot.querySelector('.paper,input[type=password]')) lost()
    } else if (offline || jobID) reconnect()
  }, options)
  scan()
  return {update, close() { events.abort(); drop() }}
}

function inventory(v, leave, job) {
  const {disks, job: last} = v.inv
  const review = disks.filter(d => d.state == 'kept' || d.state == 'encrypted' || d.state == 'unknown' && d.reason == 'inspect')
  const blocked = disks.filter(d => d.state == 'busy' || d.state == 'excluded' || d.state == 'unknown' && d.reason != 'inspect')
  const blank = disks.filter(d => d.state == 'blank')
  const options = review.filter(d => !d.members?.length || d.id == d.members[0])
  const newLayout = !!blank.length && allow(v, 'create')
  v.show(t('store.open'), t('store.previewHint'), [
    disks.length ? plate(disks) : notice(t('store.none')),
    list(blocked.map(d => row({title: name(d), text: safe(t(`store.reason.${d.reason}`), t(`store.state.${d.state}`))}))),
  ], [
    last && list(row({title: phase(last), text: operation(last), open: () => job(last)})),
    !!options.length && heading(t('store.keepFirst')),
    list(options.map(d => row({title: t('store.inspect', {name: name(d)}), text: d.format || t('store.inspectHint'),
      open: () => preview(v, d)}))),
    newLayout && key(t('store.new'), () => chooseDisks(v, [])),
    !!blank.length && !newLayout && !v.inv.summary?.managed && note(t('store.unavailable')),
    care(v), recheck(v), link(t('store.later'), leave),
  ], null)
}

function preview(v, d) {
  let disks = d.members?.length ? v.inv.disks.filter(disk => d.members.includes(disk.id)) : [d]
  const encrypted = d.state == 'encrypted'
  const inspect = async secret => {
    const answer = await v.request('preview', {revision: v.inv.revision, ids: ids(disks), secret})
    if (!answer) return
    const data = answer.data
    if (data.format == 'blank') return v.scan()
    const folders = data.folders ?? [], warnings = data.warnings ?? []
    if (warnings.includes('collision')) return v.fail('collision')
    const selected = new Set()
    const edit = () => {
      const next = () => v.plan('keep', disks, {folders: [...selected]}, {edit, folders: folders.filter(f => selected.has(f.id))})
      v.show(t('store.keepFirst'), t('store.keepHint'), [plate(disks),
        !encrypted && note(t('store.plain')), data.format != 'btrfs' && notice(t('store.legacy'))], [
        heading(t('store.folders')), !folders.length && note(t('store.noFolders')),
        folders.map(f => choice(f.name, {checked: selected.has(f.id), onchange: e => {
          if (e.target.checked) selected.add(f.id)
          else selected.delete(f.id)
        }})),
        warnings.length > 0 && notice(t('store.limited')), note(t('store.privacy')),
        allow(v, 'keep') && (!data.features || data.features.includes('keep')) && !warnings.includes('restricted')
          ? key(t('store.review'), next) : notice(t('store.unavailable')),
        encrypted ? restore(v, disks, data.restore) : !d.members?.length && migration(v, d),
        !encrypted && !d.members?.length && allow(v, 'create') && link(t('store.reuse'), () => chooseDisks(v, [d], folders)),
      ])
    }
    edit()
  }
  if (!encrypted) return inspect()
  const others = v.inv.disks.filter(x => x.state == 'encrypted' && x.physical != d.physical)
  const panel = plate(disks)
  v.show(t('store.unlock'), t('store.previewHint'), panel, [
    !!others.length && heading(t('store.extra')),
    others.map(other => choice(name(other), {onchange: e => {
      if (e.target.checked) disks.push(other)
      else disks = disks.filter(x => x.id != other.id)
      panel.replaceChildren(...plate(disks).children)
    }})),
    currentPass(t('store.preview'), inspect),
  ])
}

function impact(v, d) {
  const {action, source, copies} = d.intent
  const old = v.inv.disks.find(disk => disk.id == source)
  const notes = []
  if (action == 'keep') {
    notes.push(list(row({title: t('store.addFolder'), text: t('store.originals')}),
      row({title: d.folders.length ? t('store.groupAccess') : t('store.noGroup'),
        text: d.folders.length ? t('store.acl') : t('store.privacy')})),
      list(privateNames(d.folders).map(title => row({title}))))
  }
  if (action == 'restore') notes.push(note(d.summary.owner), note(at(moment(d.summary.at))), note(t('store.localHint')))
  if (['add', 'replace', 'rebuild'].includes(action)) notes.push(labels(v.inv, source))
  if (action == 'migrate' && old) notes.push(note(t('store.leave', {name: name(old)})))
  if (action == 'convert' && copies < v.inv.summary.copies) notes.push(notice(t('store.reduce'), 'bad'))
  if (erase(action)) {
    notes.push(notice(t('store.erase'), 'bad'))
    if (d.disks.some(disk => disk.state == 'kept')) notes.push(note(t('store.existing')),
      list(privateNames(d.erased ?? []).map(title => row({title}))))
    if (d.disks.some(disk => disk.partition)) notes.push(note(t('store.partitionRisk')))
  }
  return notes
}
