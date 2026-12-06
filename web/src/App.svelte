<script lang="ts">
  import { onMount } from 'svelte';
  import { initApiClient } from '$lib/api/client';
  import AuthModal from '$lib/components/AuthModal.svelte';
  import Sidebar from '$lib/components/Sidebar.svelte';
  import StatusBar from '$lib/components/StatusBar.svelte';
  import ToastHost from '$lib/components/ToastHost.svelte';
  import UserInfoModal from '$lib/components/UserInfoModal.svelte';
  import { router } from '$lib/stores/router.svelte';
  import { sse } from '$lib/stores/sse.svelte';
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

  let authOpen = $state(false);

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
    height: 100vh;
    width: 100vw;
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

  @media (max-width: 760px) {
    .shell {
      flex-direction: column;
    }
  }
</style>
