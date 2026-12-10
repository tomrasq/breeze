(() => {
  const state = {
    config: null,
    sessions: [],
    currentSessionId: null,
    sending: false,
  };

  const el = {
    sessionList: document.getElementById('session-list'),
    messagesScroll: document.getElementById('messages-scroll'),
    messages: document.getElementById('messages'),
    empty: document.getElementById('empty-state'),
    composer: document.getElementById('composer'),
    prompt: document.getElementById('prompt'),
    sendBtn: document.getElementById('send-btn'),
    newChat: document.getElementById('new-chat'),
    clearChat: document.getElementById('clear-chat'),
    modelSelect: document.getElementById('model-select'),
    configMeta: document.getElementById('config-meta'),
    chatTitle: document.getElementById('chat-title'),
    chatSubtitle: document.getElementById('chat-subtitle'),
    toolStatus: document.getElementById('tool-status'),
    modal: document.getElementById('confirm-modal'),
    modalTitle: document.getElementById('confirm-title'),
    modalBody: document.getElementById('confirm-body'),
    modalCancel: document.getElementById('confirm-cancel'),
    modalOk: document.getElementById('confirm-ok'),
  };

  async function api(path, opts = {}) {
    const res = await fetch(path, {
      headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) },
      ...opts,
    });
    if (!res.ok) {
      const text = await res.text();
      throw new Error(text || res.statusText);
    }
    const ct = res.headers.get('content-type') || '';
    if (ct.includes('application/json')) return res.json();
    return res.text();
  }

  function escapeHtml(s) {
    return String(s)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function scrollToBottom() {
    const scroller = el.messagesScroll || el.messages;
    scroller.scrollTop = scroller.scrollHeight;
  }

  function confirmDialog(title, body) {
    el.modalTitle.textContent = title;
    el.modalBody.textContent = body;
    el.modal.hidden = false;
    return new Promise((resolve) => {
      const cleanup = (result) => {
        el.modal.hidden = true;
        el.modalCancel.onclick = null;
        el.modalOk.onclick = null;
        el.modal.querySelector('.modal-backdrop').onclick = null;
        document.removeEventListener('keydown', onKey);
        resolve(result);
      };
      const onKey = (e) => { if (e.key === 'Escape') cleanup(false); };
      el.modalCancel.onclick = () => cleanup(false);
      el.modalOk.onclick = () => cleanup(true);
      el.modal.querySelector('.modal-backdrop').onclick = () => cleanup(false);
      document.addEventListener('keydown', onKey);
      el.modalOk.focus();
    });
  }

  function setToolStatus(text) {
    el.toolStatus.textContent = text || '';
  }

  function currentSession() {
    return state.sessions.find(s => s.id === state.currentSessionId) || null;
  }

  async function loadConfig() {
    state.config = await api('/api/config');
    el.modelSelect.innerHTML = '';
    for (const m of state.config.models) {
      const opt = document.createElement('option');
      opt.value = m.name;
      opt.textContent = `${m.name} (${m.model})`;
      if (m.current) opt.selected = true;
      el.modelSelect.appendChild(opt);
    }
    el.configMeta.textContent = state.config.config_path || '';
  }

  async function loadSessions() {
    const data = await api('/api/sessions');
    state.sessions = data.sessions || [];
    renderSessionList();
  }

  function renderSessionList() {
    el.sessionList.innerHTML = '';
    if (!state.sessions.length) {
      const empty = document.createElement('div');
      empty.className = 'px-2 py-2 text-xs text-ink-faint';
      empty.textContent = 'No chats yet.';
      el.sessionList.appendChild(empty);
      return;
    }
    for (const s of state.sessions) {
      const active = s.id === state.currentSessionId;
      const item = document.createElement('div');
      item.className = 'session-item group flex w-full items-start justify-between gap-2 rounded-[10px] border px-2.5 py-2.5 text-left ' +
        (active ? 'border-line bg-surface shadow-[0_1px_2px_rgba(0,0,0,0.04),0_6px_16px_rgba(0,0,0,0.03)]' : 'border-transparent bg-transparent hover:bg-muted');

      const main = document.createElement('button');
      main.className = 'min-w-0 flex-1 bg-transparent p-0 text-left';
      main.innerHTML = `
        <div class="truncate text-sm font-medium text-ink">${escapeHtml(s.title || 'New chat')}</div>
        <div class="mt-0.5 truncate text-xs text-ink-muted">${escapeHtml(s.model || '')}</div>
      `;
      main.onclick = () => selectSession(s.id);

      const del = document.createElement('button');
      del.className = 'session-delete inline-flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-md bg-transparent p-0 text-base leading-none text-ink-faint hover:bg-[#efe3df] hover:text-[#a84f2d]';
      del.type = 'button';
      del.title = 'Delete chat';
      del.setAttribute('aria-label', 'Delete chat');
      del.textContent = '×';
      del.onclick = async (e) => {
        e.stopPropagation();
        const ok = await confirmDialog('Delete chat?', `Delete "${s.title || 'New chat'}"? This cannot be undone.`);
        if (!ok) return;
        await api(`/api/sessions/${s.id}`, { method: 'DELETE' });
        state.sessions = state.sessions.filter(x => x.id !== s.id);
        if (state.currentSessionId === s.id) {
          state.currentSessionId = state.sessions[0] ? state.sessions[0].id : null;
        }
        renderSessionList();
        if (state.currentSessionId) {
          await selectSession(state.currentSessionId);
        } else {
          renderMessages();
        }
      };

      item.appendChild(main);
      item.appendChild(del);
      el.sessionList.appendChild(item);
    }
  }

  function renderMessages() {
    const sess = currentSession();
    el.messages.innerHTML = '';
    if (!sess || !sess.messages || sess.messages.length === 0) {
      el.messages.appendChild(el.empty);
      el.empty.style.display = '';
      el.chatTitle.textContent = sess ? sess.title : 'New chat';
      el.chatSubtitle.textContent = sess ? `Model: ${sess.model}` : 'A calm space to think with a model.';
      return;
    }
    el.empty.style.display = 'none';
    el.chatTitle.textContent = sess.title || 'New chat';
    el.chatSubtitle.textContent = `Model: ${sess.model}`;

    for (const msg of sess.messages) {
      if (msg.kind === 'tool_call' || msg.role === 'tool') {
        el.messages.appendChild(renderToolBlock(msg));
        continue;
      }
      if (msg.role !== 'user' && msg.role !== 'assistant') continue;
      el.messages.appendChild(renderMessage(msg));
    }
    scrollToBottom();
  }

  function renderMessage(msg) {
    const wrap = document.createElement('article');
    wrap.className = msg.role === 'user'
      ? 'mb-7 ml-auto max-w-[min(780px,85%)]'
      : 'mb-7 max-w-[820px]';
    const who = msg.role === 'user' ? 'You' : 'Breeze';
    const body = msg.role === 'assistant'
      ? `<div class="prose px-0.5 py-0.5">${msg.html || ('<pre>' + escapeHtml(msg.content || '') + '</pre>')}</div>`
      : `<div class="whitespace-pre-wrap rounded-2xl rounded-br-md border border-[#e5e1da] bg-[#eceae5] px-4 py-3.5 text-[15px] leading-[1.7]">${escapeHtml(msg.content || '')}</div>`;
    wrap.innerHTML = `
      <div class="mb-2 flex items-center gap-2.5">
        <div class="text-[13px] font-semibold ${msg.role === 'user' ? 'text-ink-muted' : 'text-accent'}">${who}</div>
      </div>
      ${body}
    `;
    return wrap;
  }

  function renderToolBlock(msg) {
    const wrap = document.createElement('div');
    wrap.className = 'my-2 mb-3 max-w-[820px]';
    const name = msg.name || 'tool';
    const label = msg.role === 'tool' ? `Tool result: ${name}` : `Tool call: ${name}`;
    const body = msg.content || '(no content)';
    const openAttr = (body.length < 500 && msg.role !== 'tool') ? ' open' : '';
    wrap.innerHTML = `
      <details class="overflow-hidden rounded-[10px] border border-line-light bg-[#fbfaf8]"${openAttr}>
        <summary class="cursor-pointer select-none list-none px-3 py-2.5 text-[13px] text-ink-muted hover:text-ink">${escapeHtml(label)}</summary>
        <div class="whitespace-pre-wrap border-t border-line-light px-3 pb-3 pt-3 font-mono text-xs leading-[1.6] text-[#5e5a55]">${escapeHtml(body)}</div>
      </details>
    `;
    return wrap;
  }

  function makeStreamingNode() {
    const node = document.createElement('article');
    node.className = 'message assistant streaming mb-7 max-w-[820px]';
    node.innerHTML = `
      <div class="mb-2 flex items-center gap-2.5"><div class="text-[13px] font-semibold text-accent">Breeze</div></div>
      <div class="message-body px-0.5 py-0.5">
        <div class="flex items-center gap-2.5">
          <span class="working text-ink-faint italic">Thinking…</span>
          <button class="toggle-process inline-flex h-5 w-5 items-center justify-center rounded-full border border-line bg-surface p-0 text-[13px] leading-none text-ink-muted hover:bg-muted hover:text-ink" type="button" aria-label="Show process" title="Show process">+</button>
        </div>
        <div class="process-content mt-2.5 border-t border-dashed border-line-light pt-2.5 text-sm text-ink-muted" hidden></div>
      </div>
    `;
    const toggle = node.querySelector('.toggle-process');
    const process = node.querySelector('.process-content');
    toggle.addEventListener('click', () => {
      const open = process.hasAttribute('hidden');
      if (open) { process.removeAttribute('hidden'); toggle.textContent = '–'; toggle.title = 'Hide process'; }
      else { process.setAttribute('hidden', ''); toggle.textContent = '+'; toggle.title = 'Show process'; }
    });
    return node;
  }

  function renderStreamingAssistantHTML(html) {
    let node = el.messages.querySelector('.message.assistant.streaming');
    if (!node) {
      node = makeStreamingNode();
      el.messages.appendChild(node);
    }
    const process = node.querySelector('.process-content');
    if (process) {
      process.innerHTML = html ? `<div class="prose">${html}</div>` : '';
    } else {
      node.querySelector('.message-body').innerHTML = html ? `<div class="prose">${html}</div>` : '';
    }
    const label = node.querySelector('.working');
    if (label) label.textContent = html ? 'Generating…' : 'Thinking…';
    scrollToBottom();
    return node;
  }

  async function selectSession(id) {
    state.currentSessionId = id;
    renderSessionList();
    const sess = await api(`/api/sessions/${id}`);
    const idx = state.sessions.findIndex(s => s.id === id);
    if (idx >= 0) state.sessions[idx] = sess;
    if (sess.model) el.modelSelect.value = sess.model;
    renderMessages();
  }

  async function createSession() {
    const model = el.modelSelect.value || (state.config && state.config.current_model) || '';
    const sess = await api('/api/sessions', { method: 'POST', body: JSON.stringify({ model }) });
    state.sessions.unshift(sess);
    state.currentSessionId = sess.id;
    renderSessionList();
    renderMessages();
    el.prompt.focus();
    return sess;
  }

  async function ensureSession() {
    if (state.currentSessionId) return currentSession();
    return createSession();
  }
  async function sendPrompt() {
    const prompt = el.prompt.value.trim();
    if (!prompt || state.sending) return;

    const sess = await ensureSession();
    state.sending = true;
    el.sendBtn.disabled = true;
    el.sendBtn.textContent = '...';
    el.prompt.value = '';
    autoResize();
    setToolStatus('');

    // optimistic user message
    sess.messages = sess.messages || [];
    sess.messages.push({ role: 'user', content: prompt });
    if (sess.title === 'New chat') sess.title = prompt.slice(0, 60);
    renderSessionList();
    renderMessages();
    // Show immediate placeholder so the response never "disappears".
    const placeholder = makeStreamingNode();
    el.messages.appendChild(placeholder);
    scrollToBottom();

    let assistantText = '';
    let sawDone = false;
    try {
      const res = await fetch(`/api/sessions/${sess.id}/chat`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ prompt, model: el.modelSelect.value || sess.model }),
      });
      if (!res.ok || !res.body) {
        throw new Error(await res.text() || 'Request failed');
      }

      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = '';

      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        let sep;
        while ((sep = buffer.indexOf('\n\n')) !== -1) {
          const frame = buffer.slice(0, sep);
          buffer = buffer.slice(sep + 2);
          const event = parseSSEFrame(frame);
          if (!event) continue;

          if (event.event === 'render') {
            assistantText = event.data.html || '';
            renderStreamingAssistantHTML(assistantText);
          } else if (event.event === 'delta') {
            assistantText += event.data.text || '';
            renderStreamingAssistantHTML('<pre>' + escapeHtml(assistantText) + '</pre>');
          } else if (event.event === 'tool') {
            setToolStatus(`Using tool: ${event.data.name || ''} ${event.data.args || ''}`.trim());
          } else if (event.event === 'tool_result') {
            setToolStatus(`Tool ${event.data.name || ''} finished.`);
          } else if (event.event === 'reset') {
            const streaming = el.messages.querySelector('.message.assistant.streaming');
            if (streaming) {
              const process = streaming.querySelector('.process-content');
              const hasText = assistantText && assistantText.trim() !== '';
              if (hasText && process) {
                // Preserve intermediate text as a visible assistant message.
                streaming.classList.remove('streaming');
                const body = streaming.querySelector('.message-body');
                body.innerHTML = `<div class="prose">${assistantText}</div>`;
                // Create a fresh streaming placeholder for the next round.
                const next = makeStreamingNode();
                next.querySelector('.working').textContent = 'Working…';
                el.messages.appendChild(next);
              } else {
                const label = streaming.querySelector('.working');
                const proc = streaming.querySelector('.process-content');
                if (label) label.textContent = 'Working…';
                if (proc) proc.innerHTML = '';
              }
            }
            assistantText = '';
          } else if (event.event === 'error') {
            throw new Error(event.data.error || 'Unknown error');
          } else if (event.event === 'done') {
            sawDone = true;
            assistantText = event.data.content || assistantText;
          }
        }
      }

      if (!sawDone && !assistantText) {
        throw new Error('No response received.');
      }

      // Finalize: reload canonical session from server (includes tool logs + final answer).
      const streaming = el.messages.querySelector('.message.assistant.streaming');
      if (streaming) streaming.remove();
      setToolStatus('');
      await loadSessions();
      await selectSession(sess.id);
    } catch (err) {
      setToolStatus('');
      const streaming = el.messages.querySelector('.message.assistant.streaming');
      if (streaming) streaming.remove();
      // Keep the user message visible; show error as assistant message.
      const current = currentSession();
      if (current) {
        current.messages = current.messages || [];
        current.messages.push({ role: 'assistant', content: `Error: ${err.message}` });
        renderMessages();
      }
    } finally {
      state.sending = false;
      el.sendBtn.disabled = false;
      el.sendBtn.textContent = 'Send';
      el.prompt.focus();
    }
  }

  function parseSSEFrame(frame) {
    let event = 'message';
    const dataLines = [];
    for (const line of frame.split('\n')) {
      if (line.startsWith('event:')) event = line.slice(6).trim();
      else if (line.startsWith('data:')) dataLines.push(line.slice(5).trimStart());
    }
    if (!dataLines.length) return null;
    const raw = dataLines.join('\n');
    try {
      return { event, data: JSON.parse(raw) };
    } catch {
      return { event, data: { text: raw } };
    }
  }

  function autoResize() {
    el.prompt.style.height = 'auto';
    el.prompt.style.height = Math.min(el.prompt.scrollHeight, 220) + 'px';
  }

  // Events
  el.composer.addEventListener('submit', (e) => { e.preventDefault(); sendPrompt(); });
  el.prompt.addEventListener('input', autoResize);
  el.prompt.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      sendPrompt();
    }
  });
  el.newChat.addEventListener('click', async () => { await createSession(); });
  el.clearChat.addEventListener('click', async () => {
    const sess = currentSession();
    if (!sess) return;
    await api(`/api/sessions/${sess.id}/clear`, { method: 'POST' });
    sess.messages = [];
    renderMessages();
  });
  el.modelSelect.addEventListener('change', () => {
    const sess = currentSession();
    if (sess) sess.model = el.modelSelect.value;
  });

  async function init() {
    await loadConfig();
    await loadSessions();
    if (state.sessions.length > 0) {
      await selectSession(state.sessions[0].id);
    } else {
      renderMessages();
    }
    autoResize();
  }

  init().catch(err => {
    el.messages.innerHTML = `<div class="mx-auto mt-[8vh] max-w-[620px] px-2 py-5"><p class="text-sm text-ink-muted">Failed to load Breeze UI: ${escapeHtml(err.message)}</p></div>`;
  });
})();
