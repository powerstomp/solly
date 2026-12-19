<script lang="ts">
  import Archive from '@lucide/svelte/icons/archive';
  import File from '@lucide/svelte/icons/file';
  import FileText from '@lucide/svelte/icons/file-text';
  import Image from '@lucide/svelte/icons/image';
  import Music from '@lucide/svelte/icons/music';

  interface Props {
    ext?: string;
    name?: string;
    size?: number;
  }

  let { ext = '', name = '', size = 13 }: Props = $props();

  let normalizedExt = $derived.by(() => {
    if (ext) return ext.toLowerCase().replace(/^\.+/, '');
    const dot = name.lastIndexOf('.');
    return dot >= 0 ? name.slice(dot + 1).toLowerCase() : '';
  });

  let kind = $derived.by(() => {
    switch (normalizedExt) {
      case 'flac':
      case 'wav':
      case 'alac':
      case 'aiff':
      case 'ape':
      case 'wv':
      case 'dsf':
      case 'dff':
      case 'mp3':
      case 'opus':
      case 'ogg':
      case 'aac':
      case 'm4a':
      case 'wma':
        return 'audio';
      case 'jpg':
      case 'jpeg':
      case 'png':
      case 'gif':
      case 'webp':
      case 'bmp':
        return 'image';
      case 'zip':
      case 'rar':
      case '7z':
      case 'tar':
      case 'gz':
        return 'archive';
      case 'log':
      case 'cue':
      case 'lrc':
      case 'txt':
      case 'nfo':
      case 'md5':
      case 'sfv':
      case 'm3u':
      case 'm3u8':
      case 'pdf':
        return 'doc';
      default:
        return 'other';
    }
  });
</script>

<span class="file-type-icon kind-{kind}" aria-hidden="true">
  {#if kind === 'audio'}
    <Music {size} />
  {:else if kind === 'image'}
    <Image {size} />
  {:else if kind === 'archive'}
    <Archive {size} />
  {:else if kind === 'doc'}
    <FileText {size} />
  {:else}
    <File {size} />
  {/if}
</span>

<style>
  .file-type-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    color: var(--color-text-dim);
  }

  .kind-audio {
    color: var(--color-accent);
    opacity: 0.85;
  }

  .kind-doc {
    color: var(--color-ok);
    opacity: 0.8;
  }

  .kind-image {
    color: var(--color-warn);
    opacity: 0.85;
  }
</style>
