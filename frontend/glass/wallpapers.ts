import { onMounted, onUnmounted, ref, useTemplateRef, watch } from 'vue'

type Preview = { id: number; name: string; thumbnail: string }

// Numeric keys hold originals. Keep the selected key and the thumbnail list
// separate so startup only needs to load the selected image.
function transaction<T = void>(
  mode: IDBTransactionMode,
  run: (files: IDBObjectStore, history: IDBObjectStore) => (() => T) | void
) {
  return new Promise<T>((resolve, reject) => {
    const open = indexedDB.open('xiaosi.glass.wallpapers', 1)
    open.onupgradeneeded = () => {
      open.result.createObjectStore('files', { autoIncrement: true })
      open.result.createObjectStore('history', { keyPath: 'id' })
    }
    open.onerror = () => reject(open.error)
    open.onsuccess = () => {
      const db = open.result
      try {
        const tx = db.transaction(['files', 'history'], mode)
        tx.onabort = () => reject(tx.error)
        const result = run(tx.objectStore('files'), tx.objectStore('history'))
        tx.oncomplete = () => resolve(result?.() as T)
      } catch (error) {
        reject(error)
      } finally {
        db.close()
      }
    }
  })
}

function activeWallpaper() {
  return transaction('readonly', (files) => {
    const active = files.get('active')
    let image: IDBRequest | undefined
    active.onsuccess = () => {
      if (active.result) image = files.get(active.result)
    }
    return () => ({
      id: active.result as number | undefined,
      file: image?.result as File | undefined
    })
  })
}

function saveWallpaper(file: File, image: HTMLImageElement) {
  const canvas = document.createElement('canvas')
  const scale = Math.min(1, 240 / image.naturalWidth, 180 / image.naturalHeight)
  canvas.width = Math.max(1, Math.round(image.naturalWidth * scale))
  canvas.height = Math.max(1, Math.round(image.naturalHeight * scale))
  canvas.getContext('2d')!.drawImage(image, 0, 0, canvas.width, canvas.height)
  const thumbnail = canvas.toDataURL('image/jpeg', 0.8)
  return transaction('readwrite', (files, history) => {
    const add = files.add(file)
    add.onsuccess = () => {
      history.put({ id: add.result, name: file.name, thumbnail })
      files.put(add.result, 'active')
    }
    return () => add.result as number
  })
}

function removeWallpaper(id?: number) {
  return transaction('readwrite', (files, history) => {
    if (id === undefined) {
      files.clear()
      history.clear()
    } else {
      files.delete(id)
      history.delete(id)
      const active = files.get('active')
      active.onsuccess = () => {
        if (active.result === id) files.delete('active')
      }
    }
  })
}

export function useWallpapers(
  isOpen: () => boolean,
  close: () => void,
  say: (message: string) => void
) {
  const src = ref('')
  const active = ref<number>()
  const history = ref<Preview[]>([])
  const managing = ref(false)
  const initialized = ref(false)
  const busy = ref(true)
  const unavailable = ref(false)
  const picker = useTemplateRef<HTMLInputElement>('picturePick')
  let disposed = false

  function show(url: string, id?: number) {
    if (disposed) {
      if (url) URL.revokeObjectURL(url)
      return
    }
    if (src.value) URL.revokeObjectURL(src.value)
    src.value = url
    active.value = id
  }

  watch(isOpen, async (open, _, onCleanup) => {
    if (!open) {
      managing.value = false
      history.value = []
      return
    }
    let canceled = false
    onCleanup(() => {
      canceled = true
    })
    try {
      const items = await transaction('readonly', (_, history) => {
        const list = history.getAll()
        return () => list.result.reverse() as Preview[]
      })
      if (canceled) return
      unavailable.value = false
      history.value = items
    } catch {
      if (!canceled) unavailable.value = true
    }
  })

  async function display(file: File, id?: number, restoring = false) {
    const url = URL.createObjectURL(file)
    const image = new Image()
    image.src = url
    try {
      await image.decode()
    } catch {
      URL.revokeObjectURL(url)
      say('无法显示这张图片')
      return
    }
    if (!restoring) {
      try {
        if (id) {
          await transaction('readwrite', (files) => {
            files.put(id, 'active')
          })
        } else {
          id = await saveWallpaper(file, image)
        }
      } catch {
        say('浏览器无法保存壁纸，仅在当前页面生效')
      }
    }
    show(url, id)
  }

  onMounted(async () => {
    try {
      const { id, file } = await activeWallpaper()
      if (file) await display(file, id, true)
    } catch {
      unavailable.value = true
    } finally {
      initialized.value = true
      busy.value = false
    }
  })
  onUnmounted(() => {
    disposed = true
    if (src.value) URL.revokeObjectURL(src.value)
  })

  async function pick() {
    const file = picker.value?.files?.[0]
    if (!file || busy.value) return
    picker.value!.value = ''
    close()
    busy.value = true
    try {
      await display(file)
    } finally {
      busy.value = false
    }
  }

  async function choose(id?: number) {
    close()
    busy.value = true
    try {
      if (id) {
        const file = await transaction('readonly', (files) => {
          const read = files.get(id)
          return () => read.result as File | undefined
        })
        if (file) await display(file, id)
        else say('这张壁纸已被删除')
      } else {
        show('')
        await transaction('readwrite', (files) => {
          files.delete('active')
        })
      }
    } catch {
      say(id ? '无法读取这张壁纸' : '已临时还原官方壁纸，浏览器无法保存设置')
    } finally {
      busy.value = false
    }
  }

  async function remove(id?: number) {
    const restore = !!src.value && (id === undefined || active.value === id)
    const action = id ? '删除这张壁纸' : '清空全部壁纸历史'
    if (!window.confirm(action + '？' + (restore ? '将同时还原官方壁纸。' : ''))) return
    busy.value = true
    try {
      await removeWallpaper(id)
      history.value = id ? history.value.filter((item) => item.id !== id) : []
      if (!history.value.length) managing.value = false
      if (restore) show('')
    } catch {
      say('删除失败，请重试')
    } finally {
      busy.value = false
    }
  }

  return {
    initialized,
    src,
    active,
    history,
    managing,
    busy,
    unavailable,
    browse: () => picker.value?.click(),
    pick,
    choose,
    remove
  }
}
