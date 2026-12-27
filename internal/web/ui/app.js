'use strict';
const $ = id => document.getElementById(id);
const MAX_LINES = 5000;

let status = {};
const emptyTree = () => ({ workloads: [], pods: [], namespaces: [], errors: [] });
let tree = emptyTree();
let selected = null;   // { kind, namespace, name }
let watchSource = null;
let logSource = null;
let paused = false;
let held = [];

// Cluster and model text is only ever inserted as text nodes.
function el(tag, props, ...children) {
    const node = Object.assign(document.createElement(tag), props);
    node.append(...children.filter(c => c !== null && c !== undefined && c !== ''));
    return node;
}

let token = '';

async function api(path, body) {
    const headers = { 'X-Logvoyant-Token': token };
    if (body) headers['Content-Type'] = 'application/json';
    const res = await fetch('api/' + path, { headers, method: body ? 'POST' : 'GET', body: body && JSON.stringify(body) });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
    return data;
}

// The link LogVoyant prints carries the token; --open passes a one-time ticket.
// It is remembered for this port so that reloads and new tabs keep working.
async function signIn() {
    const hash = new URLSearchParams(location.hash.slice(1));
    const ticket = new URLSearchParams(location.search).get('ticket');
    token = hash.get('token') || '';
    if (!token && ticket) token = (await api('login', { ticket }).catch(() => ({}))).token || '';
    try {
        if (token) localStorage.setItem('token', token);
        else token = localStorage.getItem('token') || '';
    } catch { /* the link still works without storage */ }
    hash.delete('token');
    history.replaceState(null, '', location.pathname + (hash.size ? '#' + hash : ''));
}
// A new link pasted into an open tab only changes the fragment.
addEventListener('hashchange', () => { if (location.hash.includes('token=')) location.reload(); });

// ---- connection ----

function applyStatus(next) {
    status = next;
    $('context').replaceChildren(...status.contexts.map(c => el('option', { value: c.name },
        c.cluster && c.cluster !== c.name ? `${c.name} (cluster ${c.cluster})` : c.name)));
    $('context').value = status.context;
    $('context-label').classList.toggle('hidden', status.contexts.length < 2);
    loadFavourites();
    renderNamespaces();
    $('banner').textContent = status.connected ? '' : `Not connected: ${status.error}`;
    $('ai-btn').textContent = status.ai.provider ? `AI: ${status.ai.provider}` : 'AI settings';
    updateButtons();
}

let switching = false; // this tab is changing cluster itself

async function connect(change) {
    switching = true;
    try {
        applyStatus(await api('connect', change));
        select(null);
        watch();
    } finally {
        switching = false;
    }
}

// Another tab may have switched the cluster: show what is connected now.
async function resync() {
    const next = await api('status');
    if (switching || next.connection === status.connection) return;
    applyStatus(next);
    select(null);
    watch();
    $('banner').textContent = `The cluster was switched elsewhere. Now showing context ${next.context}.`;
}

function watch() {
    watchSource?.close();
    tree = emptyTree();
    $('tree').replaceChildren(el('div', { className: 'item muted' }, status.connected ? 'Loading…' : 'Not connected'));
    if (!status.connected) return;
    watchSource = new EventSource('api/watch?' + new URLSearchParams({ namespace: status.namespace, connection: status.connection, token }));
    watchSource.addEventListener('snapshot', event => {
        tree = JSON.parse(event.data);
        renderTree();
    });
    watchSource.onopen = () => { if ($('banner').textContent.startsWith('Lost')) $('banner').textContent = ''; };
    watchSource.onerror = () => {
        $('banner').textContent = 'Lost connection to LogVoyant, retrying…';
        // A restarted LogVoyant has a new token, and says so here.
        resync().catch(err => { if (!(err instanceof TypeError)) report(err); });
    };
}

// ---- favourites ----

// Kept in the browser, per kubeconfig file and API server, so that a context
// repointed at another cluster starts with none.
let favourites = { namespaces: [], workloads: [] };
const favouritesKey = () => `favourites:${status.kubeconfig}|${status.server}`;

function loadFavourites() {
    let saved = {};
    try { saved = JSON.parse(localStorage.getItem(favouritesKey())) || {}; } catch { /* start empty */ }
    favourites = { namespaces: saved.namespaces || [], workloads: saved.workloads || [] };
}

function saveFavourites() {
    try { localStorage.setItem(favouritesKey(), JSON.stringify(favourites)); } catch { /* kept until reload */ }
}

function toggleFavourite(target) {
    const i = favourites.workloads.findIndex(f => same(f, target));
    if (i < 0) favourites.workloads.push({ kind: target.kind, namespace: target.namespace, name: target.name });
    else favourites.workloads.splice(i, 1);
    saveFavourites();
    renderTree();
}

// ---- namespaces ----

const OTHER = '?'; // not a valid namespace name
let namespaceOptions = '';

function renderNamespaces() {
    // A favourite that no longer exists is hidden once the list has loaded.
    const starred = favourites.namespaces.filter(n => !tree.namespaces.length || tree.namespaces.includes(n)).sort();
    const others = [...new Set([...tree.namespaces, status.namespace])]
        .filter(n => n && !starred.includes(n)).sort();
    // Rebuilding an open list would close it, so only do it on a change.
    const signature = JSON.stringify([starred, others]);
    const select = $('namespace');
    if (signature !== namespaceOptions) {
        namespaceOptions = signature;
        const option = n => el('option', { value: n }, n);
        select.replaceChildren(el('option', { value: '' }, 'All namespaces'),
            ...(starred.length ? [el('optgroup', { label: 'Favourites' }, ...starred.map(option))] : []),
            el('optgroup', { label: 'Namespaces' }, ...others.map(option)),
            el('option', { value: OTHER }, 'Other…'));
    }
    select.value = status.namespace;
    const star = favourites.namespaces.includes(status.namespace);
    $('star-namespace').textContent = star ? '★' : '☆';
    $('star-namespace').disabled = !status.namespace;
}

// ---- resource tree ----

const same = (a, b) => a && b && a.kind === b.kind && a.namespace === b.namespace && a.name === b.name;

function item(target, label, detail, cls, starrable) {
    let star = null;
    if (starrable) {
        const on = favourites.workloads.some(f => same(f, target));
        star = el('button', {
            className: 'star', title: on ? 'Remove from favourites' : 'Add to favourites',
            onclick: event => { event.stopPropagation(); toggleFavourite(target); },
        }, on ? '★' : '☆');
    }
    return el('div', {
        className: 'item' + (same(target, selected) ? ' selected' : ''),
        title: `${target.kind} ${target.namespace}/${target.name}`,
        onclick: () => select(target),
    }, el('span', {}, label), el('span', { className: cls }, detail), star);
}

function workloadItem(w, label) {
    return item(w, label, `${w.ready}/${w.desired}`, w.ready < w.desired ? 'warn' : 'muted', true);
}

function renderTree() {
    renderNamespaces();
    const query = $('search').value.toLowerCase();
    const all = !status.namespace;
    const matches = o => o.name.toLowerCase().includes(query);
    const label = o => all ? `${o.namespace}/${o.name}` : o.name;

    const nodes = tree.errors.map(e => el('div', { className: 'card bad' }, e));
    const starred = favourites.workloads.filter(matches);
    if (starred.length) nodes.push(el('h4', {}, 'Favourites'));
    nodes.push(...starred.map(f => {
        const live = tree.workloads.find(w => same(w, f));
        if (live) return workloadItem(live, label(live));
        const elsewhere = !all && f.namespace !== status.namespace;
        return item(f, f.name, elsewhere ? f.namespace : tree.synced ? 'not found' : '…', 'muted', true);
    }));
    for (const kind of ['Deployment', 'StatefulSet', 'DaemonSet', 'Job']) {
        const list = tree.workloads.filter(w => w.kind === kind && matches(w));
        if (!list.length) continue;
        nodes.push(el('h4', {}, kind + 's'));
        nodes.push(...list.map(w => workloadItem(w, label(w))));
    }
    const pods = tree.pods.filter(matches);
    if (pods.length) nodes.push(el('h4', {}, `Pods (${pods.length})`));
    nodes.push(...pods.slice(0, 1000).map(p => {
        const fine = p.status === 'Succeeded' || (p.status === 'Running' && p.ready === p.total);
        const restarts = p.restarts ? ` ↻${p.restarts}` : '';
        return item({ kind: 'Pod', namespace: p.namespace, name: p.name }, label(p),
            (p.status === 'Running' ? `${p.ready}/${p.total}` : p.status) + restarts, fine ? 'muted' : 'bad');
    }));
    if (!nodes.length) {
        nodes.push(el('div', { className: 'item muted' }, tree.synced ? 'Nothing here' : 'Loading…'));
    }
    $('tree').replaceChildren(...nodes);
    updateContainers();
}

function updateContainers() {
    const current = $('container').value;
    const list = selected?.kind === 'Pod' ? tree.pods : tree.workloads;
    const found = list.find(o => o.namespace === selected?.namespace && o.name === selected?.name
        && (selected.kind === 'Pod' || o.kind === selected.kind));
    const values = ['', ...(found?.containers || [])];
    if (values.join() === [...$('container').options].map(o => o.value).join()) return;
    $('container').replaceChildren(...values.map(v => el('option', { value: v }, v || 'all containers')));
    $('container').value = values.includes(current) ? current : '';
}

function updateButtons() {
    $('diagnose').disabled = $('ask-ai').disabled = !selected;
}

function select(target) {
    selected = target && { kind: target.kind, namespace: target.namespace, name: target.name };
    $('title').textContent = selected ? `${selected.kind} ${selected.namespace}/${selected.name}` : 'Select a workload or pod';
    $('title').className = selected ? '' : 'muted';
    $('panel').classList.add('hidden');
    $('container').value = '';
    updateButtons();
    history.replaceState(null, '', selected ? '#' + new URLSearchParams(selected) : location.pathname);
    renderTree();
    openLogs();
    showHealth();
}

// ---- problems ----

let healthRequest = 0;

// With nothing selected, show what is broken.
async function showHealth() {
    const box = $('health');
    box.classList.toggle('hidden', !!selected);
    $('logs').classList.toggle('hidden', !selected);
    const request = ++healthRequest;
    if (selected || !status.connected) return box.replaceChildren();
    box.replaceChildren(el('div', { className: 'card muted' }, 'Looking for problems…'));
    let result;
    try {
        result = await api('health?' + new URLSearchParams({ namespace: status.namespace, connection: status.connection }));
    } catch (err) {
        if (request === healthRequest) box.replaceChildren(el('div', { className: 'card bad' }, err.message));
        return;
    }
    if (request !== healthRequest) return;
    const where = status.namespace ? `namespace ${status.namespace}` : 'all namespaces';
    const head = el('div', { className: 'card' },
        el('h3', {}, result.total ? `${result.total} problem(s) in ${where}`
            : result.incomplete ? `Could not check ${where}`
                : result.warnings.length ? `No problems found in ${where}, but not everything was checked`
                    : `No problems found in ${where}`),
        el('div', { className: 'muted' }, `Checked ${result.workloads} workload(s), ${result.pods} pod(s) and warning events. Logs are read when you open one.`),
        ...result.warnings.map(w => el('code', {}, 'Not checked: ' + w)),
        el('button', { onclick: showHealth }, 'Refresh'));
    box.replaceChildren(head, ...result.problems.map(problemCard));
}

function problemCard(p) {
    const node = card(`${p.kind} ${p.namespace ? p.namespace + '/' : ''}${p.name}`, p.severity,
        p.findings.map(f => el('div', {}, el('b', {}, f.title), ...(f.evidence || []).slice(0, 2).map(e => el('code', {}, e)))));
    if (p.diagnosable) {
        node.append(el('button', { className: 'primary', onclick: () => { select(p); diagnose(false); } }, 'Diagnose with logs'));
    }
    return node;
}

// ---- logs ----

function matchesFilter(line) {
    const levels = $('level').value;
    if (levels && !levels.split(' ').includes(line.dataset.level)) return false;
    return line.textContent.toLowerCase().includes($('grep').value.toLowerCase());
}

function lineNode(log) {
    const node = el('div', { className: log.level },
        el('time', { title: log.ts }, new Date(log.ts).toLocaleTimeString()),
        el('span', { className: 'source' }, selected.kind === 'Pod' ? log.container : `${log.pod}/${log.container}`),
        log.text);
    node.dataset.level = log.level;
    node.dataset.raw = `${log.ts} ${log.pod}/${log.container} ${log.text}`;
    node.classList.toggle('hidden', !matchesFilter(node));
    return node;
}

function append(nodes) {
    const box = $('logs');
    const atBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 40;
    box.append(...nodes);
    while (box.children.length > MAX_LINES) box.firstChild.remove();
    if (atBottom) box.scrollTop = box.scrollHeight;
}

function note(text) {
    append([el('div', { className: 'muted' }, text)]);
}

function openLogs() {
    logSource?.close();
    held = [];
    $('logs').replaceChildren();
    if (!selected) return;
    const query = new URLSearchParams({ ...selected, container: $('container').value, previous: $('previous').checked, connection: status.connection, token });
    logSource = new EventSource(`api/logs?${query}&${$('range').value}`);
    const source = logSource;
    // The server replays recent lines on every connect.
    source.onopen = () => { held = []; $('logs').replaceChildren(); };
    source.addEventListener('lines', event => {
        const logs = JSON.parse(event.data);
        if (!paused) return append(logs.map(lineNode));
        held.push(...logs);
        held = held.slice(-MAX_LINES);
    });
    source.addEventListener('notice', event => note(JSON.parse(event.data)));
    source.addEventListener('end', () => {
        source.close();
        if (!$('logs').children.length) note($('previous').checked ? 'No previous run to show.' : 'No log lines.');
    });
}

function refilter() {
    for (const line of $('logs').children) {
        if (line.dataset.level) line.classList.toggle('hidden', !matchesFilter(line));
    }
}

// ---- diagnosis ----

function card(title, severity, body) {
    return el('div', { className: 'card' },
        el('h3', {}, severity ? el('span', { className: 'badge ' + severity }, severity) : null, title), ...body);
}

const list = items => items?.length ? el('ul', {}, ...items.map(i => el('li', {}, i))) : null;

async function diagnose(withAI) {
    const target = selected;
    const panel = $('findings');
    $('panel').classList.remove('hidden');
    panel.replaceChildren(el('div', { className: 'card muted' }, 'Checking…'));
    $('diagnose').disabled = $('ask-ai').disabled = true;
    try {
        const request = { ...target, ai: withAI, connection: status.connection };
        render(target, await api('diagnose', request), request);
    } catch (err) {
        panel.replaceChildren(el('div', { className: 'card bad' }, err.message));
    } finally {
        updateButtons();
    }
}

// What would be sent to the model, and the button that sends it.
function previewCard(target, preview, request) {
    const send = el('button', { className: 'primary' }, `Send to ${preview.provider}`);
    send.onclick = async () => {
        send.disabled = true;
        send.textContent = 'Asking the model…';
        try {
            render(target, await api('diagnose', { ...request, approve: preview.id }), request);
        } catch (err) {
            send.replaceWith(el('div', { className: 'bad' }, err.message));
        }
    };
    return card('Review before sending', null, [
        el('div', {}, `Model ${preview.model} at ${preview.url}. Nothing has been sent yet. Common secrets are masked, but check.`),
        el('pre', {}, ...preview.text.split(/(\[REDACTED[^\]]*\])/)
            .map(part => part.startsWith('[REDACTED') ? el('mark', {}, part) : part)), send]);
}

function render(target, result, request) {
    if (!same(target, selected)) return;
    const panel = $('findings');
    const nodes = [];
    if (result.preview) nodes.push(previewCard(target, result.preview, request));
    if (result.ai) {
        nodes.push(card(result.ai.summary, result.ai.severity,
            [el('div', { className: 'muted' }, 'AI answer, verify before acting'), el('p', {}, result.ai.root_cause), list(result.ai.fixes)]));
    }
    if (result.ai_error) nodes.push(el('div', { className: 'card bad' }, result.ai_error));
    nodes.push(...result.findings.map(f => card(f.title, f.severity,
        [el('div', {}, f.detail), list(f.fixes), ...(f.evidence || []).map(e => el('code', {}, e))])));
    if (!result.findings.length) nodes.push(el('div', { className: 'card ok' }, 'The rules found no problems.'));
    nodes.push(el('div', { className: 'card muted' }, `Checked ${result.pods} pod(s): ${result.lines} log lines from ${result.containers_read} of ${result.containers} container(s).`,
        ...result.warnings.map(w => el('code', {}, w))));
    panel.replaceChildren(...nodes);
}

// ---- controls ----

const report = err => { $('banner').textContent = err.message; };

$('context').addEventListener('change', () => connect({ context: $('context').value }).catch(report));
$('namespace').addEventListener('change', () => {
    let value = $('namespace').value;
    // For accounts that may not list namespaces.
    if (value === OTHER) value = (prompt('Namespace name') || status.namespace).trim();
    status.namespace = value;
    select(null);
    watch();
    renderNamespaces();
});
$('star-namespace').addEventListener('click', () => {
    const list = favourites.namespaces;
    const i = list.indexOf(status.namespace);
    if (i < 0) list.push(status.namespace);
    else list.splice(i, 1);
    saveFavourites();
    renderNamespaces();
});
$('search').addEventListener('input', renderTree);
['container', 'range', 'previous'].forEach(id => $(id).addEventListener('change', openLogs));
$('level').addEventListener('change', refilter);
$('grep').addEventListener('input', refilter);
$('pause').addEventListener('click', () => {
    paused = !paused;
    $('pause').textContent = paused ? 'Resume' : 'Pause';
    if (!paused) append(held.splice(0).map(lineNode));
});
$('download').addEventListener('click', () => {
    const text = [...$('logs').children].filter(n => n.dataset.raw && !n.classList.contains('hidden'))
        .map(n => n.dataset.raw).join('\n');
    const a = el('a', { href: URL.createObjectURL(new Blob([text])), download: `${selected?.name || 'logs'}.log` });
    a.click();
    URL.revokeObjectURL(a.href);
});
$('diagnose').addEventListener('click', () => diagnose(false));
$('ask-ai').addEventListener('click', () => status.ai.provider ? diagnose(true) : $('ai-btn').click());
$('problems-btn').addEventListener('click', () => select(null));
$('close-panel').addEventListener('click', () => $('panel').classList.add('hidden'));

$('kubeconfig-btn').addEventListener('click', () => {
    $('kube-path').value = status.kubeconfig;
    $('kube-error').textContent = '';
    $('kube-dialog').showModal();
    browse('');
});

let listing = {};

async function browse(dir) {
    try {
        listing = await api('files?dir=' + encodeURIComponent(dir));
    } catch (err) {
        $('kube-error').textContent = err.message;
        return;
    }
    $('kube-error').textContent = '';
    $('files-dir').textContent = listing.dir;
    $('files-up').disabled = !listing.parent;
    $('files-drives').replaceChildren(...listing.drives.map(d =>
        el('button', { type: 'button', onclick: () => browse(d) }, d.slice(0, 2))));
    $('files').replaceChildren(...listing.entries.map(e => el('div', {
        className: 'item',
        onclick: () => {
            if (e.dir) return browse(e.path);
            $('kube-path').value = e.path;
            for (const row of $('files').children) row.classList.toggle('selected', row.textContent === e.name);
        },
        ondblclick: () => { if (!e.dir) $('kube-save').click(); },
    }, el('span', {}, e.dir ? e.name + '/' : e.name))));
}
$('files-up').addEventListener('click', () => browse(listing.parent));
$('files-home').addEventListener('click', () => browse(listing.home));
$('kube-save').addEventListener('click', async () => {
    try {
        await connect({ kubeconfig: $('kube-path').value.trim() });
        $('kube-dialog').close();
    } catch (err) {
        $('kube-error').textContent = err.message;
    }
});
$('ai-btn').addEventListener('click', () => {
    $('ai-provider').value = status.ai.provider;
    $('ai-model').value = status.ai.model;
    $('ai-url').value = status.ai.provider ? status.ai.base_url : '';
    $('ai-key').value = '';
    $('ai-key').placeholder = status.ai.has_key ? 'set (leave blank to keep)' : '';
    $('ai-error').textContent = '';
    $('ai-dialog').showModal();
});
$('ai-provider').addEventListener('change', () => { $('ai-model').value = $('ai-url').value = $('ai-key').value = ''; });
$('ai-save').addEventListener('click', async () => {
    try {
        applyStatus(await api('ai', {
            provider: $('ai-provider').value, model: $('ai-model').value.trim(),
            base_url: $('ai-url').value.trim(), key: $('ai-key').value.trim(),
        }));
        $('ai-dialog').close();
    } catch (err) {
        $('ai-error').textContent = err.message;
    }
});

signIn().then(() => api('status')).then(s => {
    applyStatus(s);
    watch();
    const saved = Object.fromEntries(new URLSearchParams(location.hash.slice(1)));
    if (s.connected && saved.name) select(saved);
    else showHealth();
}).catch(report);
