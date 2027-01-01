// Six illustrative files. Never run a command or imply that these are
// actual file locations. The capacity estimate is before overhead.
import {link, note} from '../form.js'
import {size} from '../format.js'
import {h, led, t} from '../ui.js'
import {choice, consequence, copyName, heading, key, name, notice, plate, requireBackup} from './parts.js'

function estimate(disks, copies) {
  // One large disk cannot supply two copies. Discard each of the largest
  // disks in turn and bound the remaining copies by the remaining bytes.
  const sizes = disks.map(d => d.size).sort((a, b) => b - a)
  let bytes = sizes.reduce((sum, n) => sum + n, 0), bound = bytes / copies
  for (let i = 1; i < copies; i++) {
    bytes -= sizes[i - 1]
    bound = Math.min(bound, bytes / (copies - i))
  }
  return t('store.about', {size: size(Math.floor(bound))})
}

function simulator(disks) {
  const stopped = new Set(), result = h('div', {class: 'simresult', role: 'status'})
  let k
  const lanes = disks.map((d, i) => h('button', {type: 'button', class: 'lane', onclick: () => {
    if (stopped.has(i)) stopped.delete(i)
    else stopped.add(i)
    draw()
  }}))
  function draw() {
    const live = new Set()
    lanes.forEach((lane, i) => {
      const off = stopped.has(i)
      const cells = [...'ABCDEF'].map((letter, j) => {
        const has = (i - j % disks.length + disks.length) % disks.length < k
        if (has && !off) live.add(letter)
        return h('i', {class: has ? '' : 'blank'}, letter)
      })
      lane.setAttribute('aria-pressed', off)
      const label = {name: name(disks[i])}
      lane.setAttribute('aria-label', off ? t('store.restart', label) : t('store.stop', label))
      lane.replaceChildren(h('strong', {}, h('bdi', {}, name(disks[i])),
        h('span', {}, off ? t('store.stopped') : t('store.working')), led(off ? 'bad' : 'ok')),
        h('span', {class: 'cells', 'aria-hidden': 'true'}, cells))
    })
    const risk = stopped.size >= k
    const outcome = !stopped.size ? t('store.try') : !risk ? t('store.survive')
      : live.size == 6 ? t('store.uncertain') : t('store.lost', {n: 6 - live.size})
    result.replaceChildren(led(!stopped.size ? '' : risk ? 'bad' : 'ok'), h('span', {}, outcome))
  }
  return {node: h('div', {class: 'plate sim'}, lanes, result), set(copies) {
    k = copies
    stopped.clear()
    draw()
  }}
}

export function chooseDisks(v, disks, erased) {
  const compare = key(t('store.compare'), () => layout(v, [...picked], 'create', () => chooseDisks(v, [...picked], erased), {}, erased))
  const picked = new Set(disks)
  const reason = note('')
  function check() {
    const same = new Set([...picked].map(d => d.physical || d.id)).size != picked.size
    compare.disabled = same || !picked.size
    reason.textContent = same ? t('store.same') : [...picked].some(d => d.partition) ? t('store.partitionRisk') : ''
  }
  const choices = v.inv.disks.filter(d => d.state == 'blank' || disks.includes(d) && d.state == 'kept')
  check()
  v.show(t('store.new'), t('store.select'), plate(choices), [
    heading(t('store.targets')),
    choices.map(d => choice(name(d), {name: 'target', checked: picked.has(d), onchange: e => {
      if (e.target.checked) picked.add(d)
      else picked.delete(d)
      check()
    }}, t(`store.state.${d.state}`), size(d.size))),
    reason, compare,
  ])
}

export function layout(v, disks, action, back, extra = {}, erased) {
  const sim = simulator(disks), change = action == 'convert', current = change ? v.inv.summary.copies : 0
  let copies = current || Math.min(2, disks.length)
  const review = key(change ? t('store.review') : t('store.use'), () => {
    const accept = () => v.plan(action, disks, {copies, ...extra}, {erased})
    if (copies < current || disks.some(d => d.state == 'kept') || action == 'migrate') {
      v.show(copies < current ? t('store.reduce') : t('store.erase'), t('store.backup'), plate(disks), [
        heading(copyName(copies)), notice(consequence(copies), 'bad'),
        requireBackup(key(t('store.review'), accept)),
      ], back, 'bad')
    } else accept()
  })
  const update = n => {
    copies = n
    review.disabled = n == current
    sim.set(n)
  }
  update(copies)
  v.show(change ? t('store.action.convert') : t('store.how'), t('store.examples'), sim.node, [
    heading(t('store.estimate')),
    [2, 3, 1].filter(k => k <= disks.length).map(k => choice(copyName(k),
      {type: 'radio', name: 'copies', value: k, checked: copies == k, onchange: () => update(k)}, consequence(k), estimate(disks, k))),
    note(t('store.overhead')), disks.length == 1 && note(t('store.another')),
    review, !change && link(t('store.changeDisks'), back),
  ], back)
}

// A click on the far end is not a slide. A pointer must start on the knob,
// travel to the far end and be released there. End plus Enter is equivalent.
// The alternative uses the same warning, an unchecked box and a second action.
export function slide(text, confirm) {
  const thumb = h('span', {class: 'thumb', 'aria-hidden': 'true'}, '›')
  const input = h('input', {type: 'range', value: 0, min: 0, max: 100, 'aria-label': text, 'aria-describedby': 'slide-help'})
  const track = h('div', {class: 'slide'}, h('strong', {}, text), thumb, input)
  let pointer, start, armed = false
  const update = n => {
    input.value = n
    thumb.style.left = `calc(6px + (100% - 62px) * ${n / 100})`
    input.setAttribute('aria-valuetext', n == 100 ? t('store.armed') : t('percent', {n}))
  }
  const reset = () => {
    pointer = null
    armed = false
    update(0)
  }
  input.onpointerdown = e => {
    e.preventDefault()
    reset()
    if (e.button || !e.isPrimary || e.clientX > thumb.getBoundingClientRect().right) return
    input.focus({preventScroll: true})
    pointer = e.pointerId
    start = e.clientX
    input.setPointerCapture(pointer)
  }
  input.onpointermove = e => {
    if (pointer != e.pointerId) return
    const r = track.getBoundingClientRect()
    update(Math.max(0, Math.min(100, Math.round((e.clientX - r.left - 31) * 100 / (r.width - 62)))))
  }
  input.onpointerup = e => {
    if (pointer != e.pointerId) return
    const r = track.getBoundingClientRect()
    const end = input.value == '100' && e.clientX >= r.right - 31 && e.clientX <= r.right && e.clientX - start >= r.width * .65 &&
      e.clientY >= r.top && e.clientY <= r.bottom
    reset()
    if (end) confirm()
  }
  input.onpointercancel = input.onlostpointercapture = input.onblur = reset
  input.onkeydown = e => {
    if (e.key == 'Tab') return
    e.preventDefault()
    const done = e.key == 'Enter' && armed && input.value == '100' && !e.repeat
    reset()
    if (e.key == 'End') {
      armed = true
      update(100)
    } else if (done) confirm()
  }
  const alternative = h('div')
  alternative.append(link(t('store.accessible'), () => {
    const submit = key(text, confirm)
    submit.disabled = true
    const check = choice(t('store.consent'), {name: 'consent', onchange: e => { submit.disabled = !e.target.checked }})
    alternative.replaceChildren(check, submit)
    check.querySelector('input').focus()
  }))
  reset()
  return [track, h('p', {class: 'small', id: 'slide-help'}, t('store.slide')), alternative]
}
