(() => {
  const state = {
    config: null,
    sessions: [],
    currentSessionId: null,
    sending: false,
  };

  const el = {
    sessionList: document.getElementById('session-list'),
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

  function renderMarkdown(text) {
    if (!text) return '';
    const codeBlocks = [];
    let s = String(text).replace(/\r\n/g, '\n');
    s = s.replace(/```([^\n`]*)\n([\s\S]*?)```/g, (_, lang, code) => {
      const i = codeBlocks.length;
      codeBlocks.push({ lang: (lang || '').trim(), code });
      return `\n@@CODEBLOCK_${i}@@\n`;
    });

    const lines = s.split('\n');
    let out = '';
    let inList = null; // 'ul' | 'ol'
    let para = [];

    function flushPara() {
      if (para.length) {
        out += '<p>' + inline(para.join(' ')) + '</p>';
        para = [];
      }
    }
    function closeList() {
      if (inList) { out += `</${inList}>`; inList = null; }
    }

    for (let i = 0; i < lines.length; i++) {
      const line = lines[i];
      const trimmed = line.trim();
      const codeMatch = trimmed.match(/^@@CODEBLOCK_(\d+)@@$/);
      if (codeMatch) {
        flushPara(); closeList();
        const block = codeBlocks[Number(codeMatch[1])];
        const langClass = block.lang ? ` class="lang-${escapeHtml(block.lang)}"` : '';
        out += `<pre><code${langClass}>${escapeHtml(block.code.replace(/\n$/, ''))}</code></pre>`;
        continue;
      }
      if (!trimmed) { flushPara(); closeList(); continue; }

      const heading = line.match(/^(#{1,3})\s+(.+)$/);
      if (heading) {
        flushPara(); closeList();
        const level = heading[1].length;
        out += `<h${level}>${inline(heading[2].trim())}</h${level}>`;
        continue;
      }

      const ul = line.match(/^\s*[-*]\s+(.+)$/);
      if (ul) {
        flushPara();
        if (inList !== 'ul') { closeList(); out += '<ul>'; inList = 'ul'; }
        out += `<li>${inline(ul[1])}</li>`;
        continue;
      }
      const ol = line.match(/^\s*\d+\.\s+(.+)$/);
      if (ol) {
        flushPara();
        if (inList !== 'ol') { closeList(); out += '<ol>'; inList = 'ol'; }
        out += `<li>${inline(ol[1])}</li>`;
        continue;
      }
      const quote = line.match(/^>\s?(.*)$/);
      if (quote) {
        flushPara(); closeList();
        out += `<blockquote><p>${inline(quote[1])}</p></blockquote>`;
        continue;
      }
      if (/^(-{3,}|\*{3,}|_{3,})$/.test(trimmed)) {
        flushPara(); closeList();
        out += '<hr>';
        continue;
      }

      closeList();
      para.push(trimmed);
    }
    flushPara(); closeList();
    return out;
  }

  function inline(text) {
    let s = escapeHtml(text);
    const codes = [];
    s = s.replace(/`([^`]+)`/g, (_, code) => {
      const i = codes.length;
      codes.push(code);
      return `@@INLINECODE_${i}@@`;
    });
    // Restore inline code placeholders BEFORE emphasis processing, so the
    // bold/italic regexes cannot match across them and destroy them.
    s = s.replace(/@@INLINECODE_(\d+)@@/g, (_, i) => `<code>${codes[Number(i)]}</code>`);
    s = s.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>');
    s = s.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
    s = s.replace(/__([^_]+)__/g, '<strong>$1</strong>');
    s = s.replace(/(^|[^\*])\*([^*\n]+)\*(?!\*)/g, '$1<em>$2</em>');
    s = s.replace(/(^|[^_])_([^_\n]+)_(?!_)/g, '$1<em>$2</em>');
    return s;
  }

  function scrollToBottom() {
    el.messages.scrollTop = el.messages.scrollHeight;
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
      empty.className = 'session-meta';
      empty.style.padding = '8px';
      empty.textContent = 'No chats yet.';
      el.sessionList.appendChild(empty);
      return;
    }
    for (const s of state.sessions) {
      const item = document.createElement('div');
      item.className = 'session-item' + (s.id === state.currentSessionId ? ' active' : '');

      const main = document.createElement('button');
      main.className = 'session-item-main';
      main.style.background = 'transparent';
      main.style.border = 'none';
      main.style.padding = '0';
      main.style.textAlign = 'left';
      main.style.cursor = 'pointer';
      main.innerHTML = `
        <div class="session-title">${escapeHtml(s.title || 'New chat')}</div>
        <div class="session-meta">${escapeHtml(s.model || '')}</div>
      `;
      main.onclick = () => selectSession(s.id);

      const del = document.createElement('button');
      del.className = 'session-delete';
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
    wrap.className = `message ${msg.role}`;
    const who = msg.role === 'user' ? 'You' : 'Breeze';
    const body = msg.role === 'assistant'
      ? (msg.html || ('<pre>' + escapeHtml(msg.content || '') + '</pre>'))
      : escapeHtml(msg.content || '');
    wrap.innerHTML = `
      <div class="message-header">
        <div class="message-role ${msg.role}">${who}</div>
      </div>
      <div class="message-body">${body}</div>
    `;
    return wrap;
  }

  function renderToolBlock(msg) {
    const wrap = document.createElement('div');
    wrap.className = 'tool-block';
    const name = msg.name || 'tool';
    const label = msg.role === 'tool' ? `Tool result: ${name}` : `Tool call: ${name}`;
    const body = msg.content || '(no content)';
    const openAttr = (body.length < 500 && msg.role !== 'tool') ? ' open' : '';
    wrap.innerHTML = `
      <details class="tool-details"${openAttr}>
        <summary>${escapeHtml(label)}</summary>
        <div class="tool-body">${escapeHtml(body)}</div>
      </details>
    `;
    return wrap;
  }

  function renderStreamingAssistantHTML(html) {
    let node = el.messages.querySelector('.message.assistant.streaming');
    if (!node) {
      node = document.createElement('article');
      node.className = 'message assistant streaming';
      node.innerHTML = `
        <div class="message-header"><div class="message-role assistant">Breeze</div></div>
        <div class="message-body">
          <div class="thinking-row">
            <span class="working">Thinking…</span>
            <button class="toggle-process" type="button" aria-label="Show process" title="Show process">+</button>
          </div>
          <div class="process-content" hidden></div>
        </div>
      `;
      const toggle = node.querySelector('.toggle-process');
      const process = node.querySelector('.process-content');
      toggle.addEventListener('click', () => {
        const open = process.hasAttribute('hidden');
        if (open) { process.removeAttribute('hidden'); toggle.textContent = '–'; toggle.title = 'Hide process'; }
        else { process.setAttribute('hidden', ''); toggle.textContent = '+'; toggle.title = 'Show process'; }
      });
      el.messages.appendChild(node);
    }
    const process = node.querySelector('.process-content');
    if (process) {
      process.innerHTML = html || '';
    } else {
      node.querySelector('.message-body').innerHTML = html || '';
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
    // sync model select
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
    const placeholder = document.createElement('article');
    placeholder.className = 'message assistant streaming';
    placeholder.innerHTML = `
      <div class="message-header"><div class="message-role assistant">Breeze</div></div>
      <div class="message-body">
        <div class="thinking-row">
          <span class="working">Thinking…</span>
          <button class="toggle-process" type="button" aria-label="Show process" title="Show process">+</button>
        </div>
        <div class="process-content" hidden></div>
      </div>
    `;
    const toggle = placeholder.querySelector('.toggle-process');
    const process = placeholder.querySelector('.process-content');
    toggle.addEventListener('click', () => {
      const open = process.hasAttribute('hidden');
      if (open) { process.removeAttribute('hidden'); toggle.textContent = '–'; toggle.title = 'Hide process'; }
      else { process.setAttribute('hidden', ''); toggle.textContent = '+'; toggle.title = 'Show process'; }
    });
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
                body.innerHTML = assistantText;
                // Create a fresh streaming placeholder for the next round.
                const placeholder = document.createElement('article');
                placeholder.className = 'message assistant streaming';
                placeholder.innerHTML = `
                  <div class="message-header"><div class="message-role assistant">Breeze</div></div>
                  <div class="message-body">
                    <div class="thinking-row">
                      <span class="working">Working…</span>
                      <button class="toggle-process" type="button" aria-label="Show process" title="Show process">+</button>
                    </div>
                    <div class="process-content" hidden></div>
                  </div>
                `;
                const toggle = placeholder.querySelector('.toggle-process');
                const proc = placeholder.querySelector('.process-content');
                toggle.addEventListener('click', () => {
                  const open = proc.hasAttribute('hidden');
                  if (open) { proc.removeAttribute('hidden'); toggle.textContent = '–'; toggle.title = 'Hide process'; }
                  else { proc.setAttribute('hidden', ''); toggle.textContent = '+'; toggle.title = 'Show process'; }
                });
                el.messages.appendChild(placeholder);
              } else {
                const label = streaming.querySelector('.working');
                const proc = streaming.querySelector('.process-content');
                if (label) label.textContent = 'Working…';
                if (proc) proc.innerHTML = '';
                else streaming.querySelector('.message-body').innerHTML = '<span class="working">Working…</span>';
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
    el.messages.innerHTML = `<div class="empty-state"><p>Failed to load Breeze UI: ${escapeHtml(err.message)}</p></div>`;
  });
})();
