<script lang="ts">
  import { onMount, tick } from 'svelte';
  import { IsDocumentVisible, PressedKeys, useEventListener, watch } from 'runed';
  import { initApiClient, unwrap } from '$lib/api/client';
  import { getConfig } from '$lib/api/generated/sdk.gen';
  import AuthModal from '$lib/components/AuthModal.svelte';
  import Sidebar from '$lib/components/Sidebar.svelte';
  import StatusBar from '$lib/components/StatusBar.svelte';
  import ToastHost from '$lib/components/ToastHost.svelte';
  import UserInfoModal from '$lib/components/UserInfoModal.svelte';
  import { layout } from '$lib/stores/layout.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { uiPrefs } from '$lib/stores/preferences.svelte';
  import { resolveTheme } from '$lib/stores/rankHelpers';
  import { sse } from '$lib/stores/sse.svelte';
  import { searchStateContext, SearchStateStore } from '$lib/stores/searchState.svelte';
  import { daemonStatus } from '$lib/stores/status.svelte';
  import { transfersStore } from '$lib/stores/transfers.svelte';
  import { chatNotify } from '$lib/stores/chatNotify.svelte';
  import BrowseView from './routes/BrowseView.svelte';
  import ChatView from './routes/ChatView.svelte';
  import PeersView from './routes/PeersView.svelte';
  import SearchView from './routes/SearchView.svelte';
  import SettingsView from './routes/SettingsView.svelte';
  import SharesView from './routes/SharesView.svelte';
  import TransfersView from './routes/TransfersView.svelte';
  import WishlistsView from './routes/WishlistsView.svelte';

  initApiClient();
  daemonStatus.bindSse();
  transfersStore.bindSse();
  chatNotify.bindSse();
  uiPrefs.bindSse();
  const searchState = searchStateContext.set(new SearchStateStore());

  function syncServerPrefs(): void {
    void unwrap(getConfig())
      .then((cfg) => {
        uiPrefs.syncFromDaemon(cfg);
      })
      .catch(() => {});
  }

  watch(
    () => sse.state,
    (state, prev) => {
      if (state === 'connected' && prev !== 'connected') {
        syncServerPrefs();
      }
    },
    { lazy: true },
  );

  let authOpen = $state(false);
  const schemeMq =
    typeof window !== 'undefined' ? window.matchMedia('(prefers-color-scheme: light)') : null;
  let systemPrefersLight = $state(schemeMq?.matches ?? false);
  let activeTheme = $derived(resolveTheme(uiPrefs.theme, systemPrefersLight));

  if (schemeMq) {
    useEventListener(
      () => schemeMq,
      'change',
      (e) => {
        systemPrefersLight = e.matches;
      },
    );
  }

  const docVisible = new IsDocumentVisible();
  watch(
    () => docVisible.current,
    (visible) => {
      if (!visible) return;
      void daemonStatus.refresh().catch(() => {});
      void transfersStore.refresh().catch(() => {});
      searchState.refreshAll();
      if (sse.state !== 'connected') {
        sse.restart();
      }
    },
    { lazy: true },
  );

  const keys = new PressedKeys();
  keys.onKeys(['/'], () => {
    if (layout.isTyping || authOpen) return;
    if (document.querySelector('dialog[open]')) return;
    if (router.current.id !== 'search') {
      router.navigate('search');
    }
    void tick().then(() => {
      const input = document.querySelector<HTMLInputElement>('[data-global-search-input]');
      input?.focus();
    });
  });

  $effect(() => {
    if (typeof document === 'undefined') return;
    document.documentElement.dataset.theme = activeTheme;
    document.documentElement.classList.toggle('dark', activeTheme === 'dark');
  });

  onMount(() => {
    void daemonStatus.refresh().catch(() => {});
    sse.start();
    return () => {
      sse.stop();
    };
  });
</script>

<div class="shell">
  <Sidebar />
  <div class="workspace">
    <StatusBar
      onOpenAuth={() => (authOpen = true)}
      onOpenSettings={() => router.navigate('settings')}
    />
    <main class="main-area">
      {#if router.current.id === 'search'}
        <SearchView />
      {:else if router.current.id === 'transfers'}
        <TransfersView />
      {:else if router.current.id === 'browse'}
        <BrowseView />
      {:else if router.current.id === 'chat'}
        <ChatView />
      {:else if router.current.id === 'wishlists'}
        <WishlistsView />
      {:else if router.current.id === 'shares'}
        <SharesView />
      {:else if router.current.id === 'peers'}
        <PeersView />
      {:else}
        <SettingsView />
      {/if}
    </main>
  </div>
</div>

<AuthModal open={authOpen} onOpenChange={(next) => (authOpen = next)} />
<UserInfoModal />
<ToastHost />

<style>
  .shell {
    display: flex;
    height: 100dvh;
    width: 100%;
    overflow: hidden;
  }

  .workspace {
    flex: 1;
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
  }

  .main-area {
    flex: 1;
    min-height: 0;
    overflow: hidden;
    display: flex;
    flex-direction: column;
  }
</style>
