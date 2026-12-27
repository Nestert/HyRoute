<script lang="ts">
  // Offered HyRoute update: versions, changelog, "Обновить / Позже".
  import { onDestroy } from 'svelte';
  import { api, errText, fmtBytes, type Updates } from '../api';
  import { ui } from '../state.svelte';

  let { updates, onclose, onchange }: { updates: Updates; onclose: () => void; onchange: () => void } = $props();

  let error = $state('');
  let applying = $state(false);
  // busy is set at once: updates.appStage reaches "downloading" only with
  // the next poll, and until then «Позже» and «Обновить» must be off.
  let busy = $state(false);
  // The download may take long (slow network, up to 20 minutes): «Скрыть»
  // closes the dialog and it goes on. A closed dialog never installs; the
  // package waits for «Установить…» in Settings.
  const downloading = $derived(!applying && (busy || updates.appStage === 'downloading'));
  let closed = false;
  onDestroy(() => (closed = true));

  // An offer can arrive while the power button or another editor has
  // focus. A native modal also makes dialogs *outside* .app inert.
  function present(dialog: HTMLDialogElement) {
    const previous = document.activeElement;
    dialog.showModal();
    // Enter must neither postpone the update nor install it by default.
    dialog.querySelector('h2')?.focus({ preventScroll: true });
    // Editors behind the offer have window-level Tab and Escape handlers.
    function key(event: KeyboardEvent) {
      if (event.key === 'Tab' || event.key === 'Escape') event.stopPropagation();
    }
    dialog.addEventListener('keydown', key);
    return {
      destroy() {
        dialog.removeEventListener('keydown', key);
        dialog.close();
        // Svelte may already have detached the node, in which case the
        // browser does not restore the element focused before showModal.
        if (document.activeElement === document.body && previous instanceof HTMLElement && previous.isConnected) {
          previous.focus({ preventScroll: true });
        }
      },
    };
  }

  async function start() {
    if (closed || busy || applying || updates.appStage === 'downloading') return;
    busy = true;
    error = '';
    try {
      if (updates.appStage !== 'ready') await api.DownloadAppUpdate();
      // Install only from an open dialog, never behind the user's back:
      // the downloaded update stays ready for «Установить…» in Settings.
      if (!closed) {
        applying = true;
        await api.ApplyAppUpdate(); // HyRoute exits; the updater takes over
      }
    } catch (e) {
      error = errText(e);
      applying = false;
    }
    busy = false;
    onchange();
  }

  async function later() {
    if (closed || busy || applying || !updates.app) return;
    const version = updates.app.version;
    // Dismiss immediately. A slow preference write must neither leave the
    // installer active nor close the next offer when it finally finishes.
    closed = true;
    onclose();
    try {
      await api.SkipAppVersion(version);
    } catch {}
  }
</script>

{#if updates.app}
  <dialog class="dialog panel" use:present aria-labelledby="update-title" oncancel={(e) => e.preventDefault()}>
    <h2 id="update-title" tabindex="-1">Доступно обновление HyRoute</h2>
    <p>Сейчас <b>{updates.current}</b> → новая версия <b>{updates.app.version}</b> <span class="muted">({fmtBytes(updates.app.size)})</span></p>
    <!-- The release notes scroll independently in a short window. -->
    <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
    <div class="notes" tabindex="0" role="region" aria-label="Описание изменений">{updates.app.notes || 'Описание изменений не приложено.'}</div>
    {#if updates.appStage === 'downloading' || (busy && !applying)}
      <div class="bar"><div style="width: {Math.round(updates.appProgress * 100)}%"></div></div>
      <p class="muted">Загрузка и проверка SHA256… Окно можно скрыть: загрузка продолжится, установить обновление можно будет в «Настройках».</p>
    {:else if applying}
      <p class="muted">Установка: HyRoute отключит маршрутизацию, закроется и запустится заново.</p>
    {:else}
      <p class="muted small">
        {#if ui.mac}
          HyRoute заменит приложение и перезапустит службу. На время обновления соединение прервётся.
        {:else}
          Перед установкой HyRoute снимет фильтры и остановит Hysteria. Если новая версия не запустится, вернётся текущая.
        {/if}
      </p>
    {/if}
    {#if error}
      <!-- Long errors also have an independent scroll area. -->
      <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
      <div class="note error" role="alert" tabindex="0">{error}</div>
    {/if}
    <div class="row end">
      {#if downloading}
        <button onclick={onclose}>Скрыть</button>
      {:else}
        <button onclick={later} disabled={busy || applying}>Позже</button>
      {/if}
      <button class="primary" onclick={start} disabled={busy || applying || updates.appStage === 'downloading'}>Обновить</button>
    </div>
  </dialog>
{/if}

<style>
  dialog::backdrop { background: rgba(0, 0, 0, 0.45); }
  .dialog[open] { display: flex; flex-direction: column; color: var(--text); width: min(640px, 92vw); max-height: 88vh; overflow-wrap: anywhere; }
  h2:focus { outline: none; }
  .dialog > :not(.notes) { flex: none; }
  p { margin: 0 0 12px; }
  .note.error { max-height: 18vh; overflow: auto; }
  .notes { min-height: 48px; margin-bottom: 12px; white-space: pre-wrap; background: var(--panel-2); border-radius: 6px; padding: 10px 12px; max-height: 280px; overflow: auto; font-size: 13px; user-select: text; margin-bottom: 10px; }
  .bar { margin-bottom: 8px; height: 6px; background: var(--panel-2); border-radius: 3px; overflow: hidden; }
  .bar div { height: 100%; background: var(--accent); }
  .small { font-size: 12px; }
  .end { justify-content: flex-end; }
</style>
