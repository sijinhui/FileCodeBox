<template>
  <div
    ref="root"
    class="glass-root"
    :data-tinted="hue !== null || undefined"
    :style="{ '--wall-hue': hue ?? undefined }"
    @keydown.esc="padOpen = false"
  >
    <svg id="symbols" xmlns="http://www.w3.org/2000/svg" aria-hidden="true">
      <symbol id="keyboard" viewBox="0 0 24 24">
        <rect x="1.5" y="5" width="21" height="14" rx="3" />
        <path
          d="M5.5 9h.1m4.2 0h.1m4.2 0h.1m4.2 0h.1M5.5 12.3h.1m4.2 0h.1m4.2 0h.1m4.2 0h.1M8 15.7h8"
        />
      </symbol>
      <symbol id="backspace" viewBox="0 0 24 24">
        <path
          d="M9 4h10a3 3 0 0 1 3 3v10a3 3 0 0 1-3 3H9a2 2 0 0 1-1.6-.8L2 12l5.4-7.2A2 2 0 0 1 9 4Z"
        />
        <path d="m11 9 6 6m-6 0 6-6" />
      </symbol>
      <symbol id="sliders" viewBox="0 0 24 24">
        <path d="M3 7h4m5 0h9M3 17h9m5 0h4" />
        <circle cx="9.5" cy="7" r="2.5" />
        <circle cx="14.5" cy="17" r="2.5" />
      </symbol>
      <symbol id="tray" viewBox="0 0 24 24">
        <path d="M12 3v12m-5-5 5 5 5-5M3 15v3a3 3 0 0 0 3 3h12a3 3 0 0 0 3-3v-3" />
      </symbol>
      <symbol id="plane" viewBox="0 0 24 24">
        <path
          d="M21.5 3.5 15 20a1 1 0 0 1-1.86 0l-2.62-6.57L4 10.8a1 1 0 0 1-.02-1.87L20.5 2.5a.76.76 0 0 1 1 1ZM10.6 13.4 21 3"
        />
      </symbol>
      <symbol id="history" viewBox="0 0 24 24">
        <path d="M3 4v5h5M3.4 9a9 9 0 1 1 .4 7M12 7v5l3 2" />
      </symbol>
      <symbol id="help" viewBox="0 0 24 24">
        <circle cx="12" cy="12" r="9.5" />
        <path d="M9 9a3 3 0 1 1 4.2 2.75q-1.2.6-1.2 1.9M12 17h.01" />
      </symbol>
      <symbol id="eye" viewBox="0 0 24 24">
        <path d="M2 12Q6 4.5 12 4.5T22 12Q18 19.5 12 19.5T2 12Z" />
        <circle cx="12" cy="12" r="3.4" />
      </symbol>
      <symbol id="eyeoff" viewBox="0 0 24 24">
        <path
          d="m3 3 18 18M9.5 5a10 10 0 0 1 2.5-.4q6 0 10 7.4a21 21 0 0 1-3 4M5.5 7.6A19 19 0 0 0 2 12q4 7.4 10 7.4a10 10 0 0 0 4.6-1M10 10a3 3 0 0 0 4 4"
        />
      </symbol>
      <symbol id="arrow" viewBox="0 0 24 24"><path d="M4 12h15m-6-6 6 6-6 6" /></symbol>
      <symbol id="sun" viewBox="0 0 24 24">
        <circle cx="12" cy="12" r="4" />
        <path
          d="M12 2v2m0 16v2M2 12h2m16 0h2M4.9 4.9l1.5 1.5m11.2 11.2 1.5 1.5m0-14.2-1.5 1.5M6.4 17.6l-1.5 1.5"
        />
      </symbol>
      <symbol id="moon" viewBox="0 0 24 24">
        <path d="M20.7 14A9 9 0 0 1 10 3.3a9 9 0 1 0 10.7 10.7Z" />
      </symbol>
      <symbol id="close" viewBox="0 0 24 24"><path d="m6 6 12 12M6 18 18 6" /></symbol>
      <symbol id="upload" viewBox="0 0 24 24">
        <path
          d="M12 21V9m-4 4 4-4 4 4M7 18a5.5 5.5 0 0 1-1.5-10.8A7 7 0 0 1 18.8 9 4.6 4.6 0 0 1 17 18"
        />
      </symbol>
      <symbol id="file" viewBox="0 0 24 24">
        <path
          d="M14 2H7a3 3 0 0 0-3 3v14a3 3 0 0 0 3 3h10a3 3 0 0 0 3-3V8l-6-6v6h6M8 13h8m-8 4h5"
        />
      </symbol>
      <symbol id="text" viewBox="0 0 24 24"><path d="M4 7V4h16v3M12 4v16m-4 0h8" /></symbol>
      <symbol id="down" viewBox="0 0 24 24"><path d="m6 9 6 6 6-6" /></symbol>
      <symbol id="copy" viewBox="0 0 24 24">
        <rect x="8" y="8" width="13" height="13" rx="3" />
        <path d="M16 5a3 3 0 0 0-3-3H5a3 3 0 0 0-3 3v8a3 3 0 0 0 3 3" />
      </symbol>
      <symbol id="picture" viewBox="0 0 24 24">
        <rect x="2.5" y="3.5" width="19" height="17" rx="4" />
        <circle cx="8" cy="9" r="1.7" />
        <path d="m3 17 4-3.5q1.2-1 2.4.1l2.2 2L16 11a1.7 1.7 0 0 1 2.4 0l3 3" />
      </symbol>
      <symbol id="clip" viewBox="0 0 24 24">
        <rect x="8.5" y="2" width="7" height="5" rx="2" />
        <path
          d="M8 4H6.5A2.5 2.5 0 0 0 4 6.5v13A2.5 2.5 0 0 0 6.5 22h11a2.5 2.5 0 0 0 2.5-2.5v-13A2.5 2.5 0 0 0 17.5 4H16M9 12h6m-6 4h4"
        />
      </symbol>
    </svg>
    <div class="scene" :class="{ 'default-background': !wallpaper }">
      <Wallpaper
        :src="wallpaper"
        glass
        @preview="hue = wallpaperHue($event)"
        @reset="resetWallpaper"
        @ready="wallpaperReady"
        @revealed="appearance?.showWall()"
      />
      <div class="shade"></div>
    </div>
    <header>
      <div class="brand">
        <svg viewBox="0 0 52 44" class="logo" aria-hidden="true">
          <defs>
            <linearGradient id="wing" x1=".8" y1="0" x2=".2" y2="1">
              <stop stop-color="#fff" />
              <stop offset="1" stop-color="#ffe3c2" />
            </linearGradient>
          </defs>
          <path d="M2 13 50 2 19 23z" fill="white" />
          <path d="m19 23 31-21-28 34z" fill="#db693a" />
          <path d="m22 36 4-12 24-22z" fill="#ffae71" />
          <path d="M23 24 50 2 37 41z" fill="url(#wing)" />
        </svg>
        <span>{{ config.name }}</span>
      </div>
      <div class="tools glass">
        <button
          id="pictureBtn"
          title="壁纸"
          aria-label="壁纸"
          aria-controls="pictures"
          :aria-expanded="openCard === 'pictures'"
          :aria-disabled="pictures.busy"
          @click="!pictures.busy && toggleCard('pictures')"
        >
          <svg><use href="#picture" /></svg>
        </button>
        <input
          type="file"
          id="picturePick"
          ref="picturePick"
          @change="pictures.pick"
          hidden
          accept="image/jpeg,image/png,image/webp,image/avif"
        />
        <button
          id="adjust"
          title="玻璃与壁纸"
          aria-label="玻璃与壁纸"
          aria-controls="prefs"
          :aria-expanded="openCard === 'prefs'"
          @click="toggleCard('prefs')"
        >
          <svg><use href="#sliders" /></svg>
        </button>
        <button id="light" title="切换浅色外观" aria-label="切换浅色外观">
          <svg><use href="#sun" /></svg>
        </button>
        <button id="hide" title="欣赏壁纸" aria-label="欣赏壁纸">
          <svg><use href="#eyeoff" /></svg>
        </button>
      </div>
      <ToolCard
        id="pictures"
        title="壁纸"
        close-label="关闭壁纸菜单"
        :open="openCard === 'pictures'"
        @close="closeCard(true)"
      >
        <button class="pictureAction" :disabled="pictures.busy" @click="pictures.browse">
          <svg><use href="#picture" /></svg>更换壁纸
        </button>
        <button
          class="pictureAction"
          :disabled="pictures.busy || !pictures.src"
          @click="pictures.choose()"
        >
          <svg viewBox="0 0 24 24"><path d="M3.5 4.5V10H9M4 10a8.5 8.5 0 1 1 1.6 7.7" /></svg>
          还原官方壁纸
          <small v-if="!pictures.src">使用中</small>
        </button>
        <div class="title historyTitle">
          <b>历史壁纸</b>
          <button
            v-if="pictures.history.length"
            :disabled="pictures.busy"
            @click="pictures.managing = !pictures.managing"
          >
            {{ pictures.managing ? '完成' : '管理' }}
          </button>
        </div>
        <div v-if="pictures.history.length" class="pictureGrid">
          <button
            v-for="item in pictures.history"
            :key="item.id"
            :title="item.name"
            :disabled="pictures.busy"
            :aria-label="(pictures.managing ? '删除 ' : '使用 ') + item.name"
            :aria-current="pictures.active === item.id"
            @click="pictures.managing ? pictures.remove(item.id) : pictures.choose(item.id)"
          >
            <img :src="item.thumbnail" loading="lazy" alt="" />
            <span v-if="pictures.managing"
              ><svg><use href="#close" /></svg
            ></span>
            <span v-else-if="pictures.active === item.id">
              <svg viewBox="0 0 24 24"><path d="m5 12 5 5 9-10" /></svg>
            </span>
          </button>
        </div>
        <button
          v-if="pictures.managing"
          class="clearPictures"
          :disabled="pictures.busy"
          @click="pictures.remove()"
        >
          清空历史壁纸
        </button>
        <p v-else-if="pictures.history.length">点击缩略图即可切换。壁纸仅保存在此浏览器。</p>
        <p v-else-if="pictures.unavailable" role="status">无法读取壁纸历史，仍可临时更换壁纸。</p>
        <p v-else>还没有历史壁纸。所选图片仅保存在此浏览器。</p>
      </ToolCard>
      <ToolCard
        id="prefs"
        title="玻璃与壁纸"
        close-label="关闭设置"
        :open="openCard === 'prefs'"
        @close="closeCard(true)"
      >
        <div class="prefGroup">
          <label for="alpha">玻璃透明度 <output id="alphaValue" for="alpha"></output></label>
          <input id="alpha" type="range" min="20" max="95" value="76" />
          <label for="blur">玻璃模糊 <output id="blurValue" for="blur"></output></label>
          <input id="blur" type="range" min="0" max="40" value="5" />
          <div id="options">
            <button data-preset="86,2">清透</button><button data-preset="76,5">轻磨砂</button
            ><button data-preset="52,26">柔雾</button>
          </div>
        </div>
        <div class="prefGroup" role="group" aria-labelledby="maskTitle">
          <b id="maskTitle">背景蒙版透明度</b>
          <label for="darkMask"
            ><svg aria-hidden="true"><use href="#moon" /></svg>暗色 <small>当前</small
            ><output id="darkMaskValue" for="darkMask"></output
          ></label>
          <input
            id="darkMask"
            aria-label="暗色蒙版透明度"
            type="range"
            min="0"
            max="100"
            value="55"
          />
          <label for="lightMask"
            ><svg aria-hidden="true"><use href="#sun" /></svg>亮色 <small>当前</small
            ><output id="lightMaskValue" for="lightMask"></output
          ></label>
          <input
            id="lightMask"
            aria-label="亮色蒙版透明度"
            type="range"
            min="0"
            max="100"
            value="100"
          />
          <p>数值越高，壁纸越接近原图。</p>
        </div>
        <div class="prefGroup">
          <label for="crop">壁纸取景 <output id="cropValue" for="crop"></output></label>
          <input id="crop" type="range" min="0" max="100" value="20" />
          <button id="reset" type="button" title="重置玻璃、蒙版和取景参数，保留当前壁纸">
            <svg aria-hidden="true" viewBox="0 0 24 24">
              <path d="M3.5 4.5V10H9M4 10a8.5 8.5 0 1 1 1.6 7.7" /></svg
            >恢复默认设置
          </button>
        </div>
        <p id="saveNotice" role="status" hidden>浏览器无法保存设置，当前页面仍可调整。</p>
        <a v-if="config.show_admin_addr" href="#/admin">管理后台</a>
      </ToolCard>
    </header>
    <main>
      <article class="glass" id="panel">
        <canvas id="lens" aria-hidden="true"></canvas>
        <button id="handle" aria-label="收起面板"><i></i></button>
        <div class="panelTop">
          <nav aria-label="传输方式">
            <button id="take" :aria-pressed="!sending" :disabled="isSubmitting" @click="go(false)">
              取件</button
            ><button id="give" :aria-pressed="sending" :disabled="isWorking" @click="go(true)">
              发送
            </button>
          </nav>
          <button
            @click="sending ? toggleSent() : toggleReceived()"
            id="historyBtn"
            title="传输记录"
          >
            <svg><use href="#history" /></svg><span>{{ sending ? '发送记录' : '取件记录' }}</span>
          </button>
        </div>

        <section id="receive" v-show="!sending" :aria-busy="isWorking">
          <div class="entry">
            <label
              class="code"
              id="code"
              :class="{
                'pad-open': padOpen,
                'quiet-focus': quietFocus,
                complete: code.length === 5
              }"
              :style="{ '--slot': Math.min(code.length, 4) }"
            >
              <input
                ref="pickupInput"
                type="text"
                :readonly="isWorking"
                :value="code"
                @pointerdown="quietFocus = false"
                @blur="quietFocus = false"
                @input="typeCode"
                @paste.prevent="pasteCode"
                @keydown.enter.prevent="retrieve"
                :inputmode="padOpen ? 'none' : 'text'"
                maxlength="5"
                autocomplete="off"
                data-1p-ignore="true"
                data-bwignore="true"
                data-lpignore="true"
                autocapitalize="characters"
                aria-label="5 位取件码"
                spellcheck="false"
              />
              <span
                v-for="n in 5"
                :key="n"
                :class="{ here: n === code.length + 1 }"
                aria-hidden="true"
                >{{ code[n - 1] }}</span
              >
            </label>
            <button
              class="action"
              id="fetch"
              :disabled="isWorking"
              @click="retrieve"
              aria-label="提取文件"
              title="提取文件"
            >
              <svg><use href="#arrow" /></svg>
            </button>
          </div>
          <div class="panelBottom">
            <p id="tip" role="status">
              {{
                isWorking ? '正在取件…' : code.length === 5 ? '按箭头或回车提取' : '输入 5 位取件码'
              }}
            </p>
            <button
              id="padToggle"
              aria-controls="keypad"
              :aria-expanded="padOpen"
              @click="padOpen = !padOpen"
            >
              <svg aria-hidden="true"><use href="#keyboard" /></svg
              ><span>{{ padOpen ? '隐藏屏幕键盘' : '显示屏幕键盘' }}</span>
            </button>
            <button id="paste" :disabled="isWorking" @click="clipboard">
              <svg><use href="#clip" /></svg>粘贴
            </button>
          </div>
          <div id="keypad" role="group" aria-label="屏幕键盘" v-show="padOpen" :class="{ letters }">
            <button
              v-for="key in keys.slice(0, -tail)"
              :key="key"
              :data-key="key"
              :disabled="isWorking || code.length >= 5"
              @click="code += key"
            >
              {{ key }}
            </button>
            <button
              id="padMode"
              :aria-label="letters ? '切换到数字' : '切换到字母'"
              @click="letters = !letters"
            >
              {{ letters ? '123' : 'ABC' }}
            </button>
            <button
              v-for="key in keys.slice(-tail)"
              :key="key"
              :data-key="key"
              :disabled="isWorking || code.length >= 5"
              @click="code += key"
            >
              {{ key }}
            </button>
            <button
              id="padDelete"
              :disabled="isWorking || !code"
              @click="code = code.slice(0, -1)"
              aria-label="删除最后一位"
              title="删除最后一位"
            >
              <svg aria-hidden="true"><use href="#backspace" /></svg>
            </button>
          </div>
        </section>

        <section id="send" v-show="sending">
          <div v-if="guestUploadBlocked">
            <p>{{ t('send.messages.guestUploadBlockedDesc') }}</p>
            <button
              class="action"
              @click="router.push({ path: ROUTES.LOGIN, query: { redirect: ROUTES.SEND } })"
            >
              登录后发送
            </button>
          </div>
          <form v-else @submit.prevent="handleSubmit" @paste="pastePayload">
            <div class="title">
              <h1>{{ sendType === 'file' ? '发送文件' : '发送文本' }}</h1>
              <button
                id="mode"
                type="button"
                :disabled="isSubmitting"
                @click="sendType = sendType === 'file' ? 'text' : 'file'"
              >
                <svg><use :href="sendType === 'file' ? '#text' : '#file'" /></svg
                >{{ sendType === 'file' ? '发送文本' : '发送文件' }}
              </button>
            </div>
            <input
              ref="fileInput"
              id="filePick"
              type="file"
              multiple
              hidden
              :accept="acceptedTypes === '*' ? undefined : acceptedTypes"
              @change="pick"
            />
            <button
              type="button"
              id="drop"
              v-show="sendType === 'file'"
              :class="{ over: dragging }"
              :disabled="isSubmitting"
              @click="fileInput?.click()"
              @dragover.prevent="dragging = true"
              @dragleave="dragging = false"
              @drop.prevent="drop"
            >
              <svg><use href="#upload" /></svg
              ><strong id="fileName">{{
                selectedFiles.length
                  ? selectedFiles.length + ' 个文件 · 将打包为 ZIP'
                  : selectedFile?.name || '选择或拖入文件'
              }}</strong>
              <small>{{
                isSubmitting ? '正在上传 ' + Math.round(uploadProgress) + '%' : uploadDescription
              }}</small>
            </button>
            <textarea
              v-show="sendType === 'text'"
              id="text-content"
              aria-label="发送文本"
              v-model="textContent"
              placeholder="输入或粘贴文本"
              :readonly="isSubmitting"
            ></textarea>
            <div class="expiry">
              {{ expirationMethod === 'count' ? '取件次数' : '有效时间' }}
              <div class="expiry-controls">
                <div
                  v-if="expirationMethod !== 'forever'"
                  class="stepper"
                  role="group"
                  :aria-label="expirationMethod === 'count' ? '取件次数' : '有效时间'"
                >
                  <button
                    type="button"
                    aria-label="减少数值"
                    :disabled="isSubmitting || Number(expirationValue) <= 1"
                    @click="stepExpiry(-1)"
                  >
                    −
                  </button>
                  <input
                    ref="expiryInput"
                    v-model="expirationValue"
                    type="number"
                    inputmode="numeric"
                    min="1"
                    step="1"
                    required
                    aria-label="有效期数值"
                    :disabled="isSubmitting"
                    @input="pulseField"
                    @invalid="shake(expiryInput)"
                  />
                  <button
                    type="button"
                    aria-label="增加数值"
                    :disabled="isSubmitting"
                    @click="stepExpiry(1)"
                  >
                    +
                  </button>
                </div>
                <select
                  id="term"
                  aria-label="有效期单位"
                  v-model="expirationMethod"
                  :disabled="isSubmitting"
                  @change="pulseField"
                >
                  <option v-for="e in expirationOptions" :key="e.value" :value="e.value">
                    {{ e.label }}
                  </option></select
                ><svg><use href="#down" /></svg>
              </div>
            </div>
            <button type="submit" id="post" class="action" :disabled="isSubmitting">
              {{ isSubmitting ? '正在发送…' : '生成取件码' }}<svg><use href="#plane" /></svg>
            </button>
          </form>
        </section>
      </article>
    </main>
    <button id="helpBtn" title="使用帮助" aria-label="使用帮助">
      <svg><use href="#help" /></svg><span>使用帮助</span>
    </button>
    <button id="restore" class="glass" hidden aria-label="显示面板" title="显示面板">
      <svg><use href="#eye" /></svg>
    </button>
    <dialog class="glass">
      <div class="title">
        <h2></h2>
        <button id="dismiss" aria-label="关闭">
          <svg><use href="#close" /></svg>
        </button>
      </div>
      <div id="detail"></div>
    </dialog>
    <div id="toast" role="status"></div>
  </div>
  <SideDrawer :visible="showReceived" :title="$t('retrieve.recordsDrawer')" @close="toggleReceived">
    <FileRecordList
      :records="records"
      @view-details="viewDetails"
      @download-record="downloadRecord"
      @delete-record="deleteRecord"
    />
  </SideDrawer>

  <FileDetailModal
    :visible="!!selectedRecord"
    :record="selectedRecord"
    @close="closeDetails"
    @preview-content="showContentPreview"
    @preview-file="showFilePreview"
  />

  <ContentPreviewModal
    :visible="showPreview"
    :rendered-content="renderedContent"
    @close="closeContentPreview"
    @copy-content="copyContent"
  />

  <MediaPreviewModal
    :visible="showMediaPreview"
    :record="previewMediaRecord"
    @close="closeFilePreview"
  />
  <SideDrawer :visible="showSent" :title="t('send.sendRecords')" @close="toggleSent">
    <SentRecordList
      :records="sendRecords"
      @copy-link="copySentRecordLink"
      @view-details="viewSent"
      @delete-record="deleteSent"
    />
  </SideDrawer>

  <SentRecordDetailModal
    :record="sentDetail"
    :get-q-r-code-value="getQRCodeValue"
    @close="closeSent"
    @copy-code="copySentRecordCode"
    @copy-link="copySentRecordLink"
    @copy-wget="copySentRecordWgetCommand"
  />
</template>
<script setup lang="ts">
import { computed, onMounted, onUnmounted, provide, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { useRetrieveFlow, useSendFlow, useSiteBackground } from '@/composables'
import { readClipboardText } from '@/utils/clipboard'
import { ROUTES } from '@/constants'
import { mountGlass } from './appearance.js'
import ToolCard from './ToolCard.vue'
import { useWallpapers } from './wallpapers'
import { wallpaperHue } from './palette'
import Wallpaper from '@/components/Wallpaper.vue'
import SideDrawer from '@/components/common/SideDrawer.vue'
import FileDetailModal from '@/components/common/FileDetailModal.vue'
import FileRecordList from '@/components/common/FileRecordList.vue'
import ContentPreviewModal from '@/components/common/ContentPreviewModal.vue'
import MediaPreviewModal from '@/components/common/MediaPreviewModal.vue'
import SentRecordList from '@/components/common/SentRecordList.vue'
import SentRecordDetailModal from '@/components/common/SentRecordDetailModal.vue'
const { t } = useI18n()
const route = useRoute(),
  router = useRouter()
const sending = computed(() => route.path === ROUTES.SEND)
const quietFocus = ref(!sending.value && matchMedia('(hover: hover) and (pointer: fine)').matches)
const root = ref<HTMLElement>(),
  pickupInput = ref<HTMLInputElement>(),
  expiryInput = ref<HTMLInputElement>(),
  fileInput = ref<HTMLInputElement>()
const padOpen = ref(false),
  letters = ref(false),
  dragging = ref(false),
  dark = ref(true)
provide('isDarkMode', dark)
const keys = computed(() => Array.from(letters.value ? 'ABCDEFGHIJKLMNOPQRSTUVWXYZ' : '1234567890'))
const tail = computed(() => (letters.value ? 2 : 1))
const { backgroundUrl } = useSiteBackground()
type Card = 'pictures' | 'prefs'
const openCard = ref<Card>()
function toggleCard(card: Card) {
  openCard.value = openCard.value === card ? undefined : card
}
function closeCard(focus = false) {
  if (focus && openCard.value) {
    root.value
      ?.querySelector<HTMLButtonElement>(`[aria-controls="${openCard.value}"]`)
      ?.focus({ preventScroll: true })
  }
  openCard.value = undefined
}
const pictures = reactive(
  useWallpapers(
    () => openCard.value === 'pictures',
    () => closeCard(true),
    (message) => appearance?.say(message)
  )
)
const wallpaper = computed(() => pictures.src || (pictures.initialized ? backgroundUrl.value : ''))
watch(
  () => pictures.src,
  (url) => appearance?.setCustom(!!url)
)
const hue = ref<number | null>(null)
function wallpaperReady(media: HTMLImageElement | HTMLVideoElement) {
  // Local wallpapers have no OSS preview. Sample the decoded original instead.
  if (pictures.src && media instanceof HTMLImageElement) hue.value = wallpaperHue(media)
  appearance?.layout()
}
function resetWallpaper() {
  hue.value = null
  appearance?.resetWall()
}
const {
  code,
  isWorking,
  records,
  selectedRecord,
  previewMediaRecord,
  showDrawer: showReceived,
  showPreview,
  showMediaPreview,
  renderedContent,
  closeContentPreview,
  closeFilePreview,
  closeDetails,
  copyContent,
  deleteRecord,
  downloadRecord,
  handleSubmit: submitCode,
  showContentPreview,
  showFilePreview,
  toggleDrawer: toggleReceived,
  viewDetails
} = useRetrieveFlow()
const {
  config,
  guestUploadBlocked,
  sendType,
  selectedFile,
  selectedFiles,
  textContent,
  expirationMethod,
  expirationValue,
  uploadProgress,
  acceptedTypes,
  showDrawer: showSent,
  selectedRecord: sentDetail,
  isSubmitting,
  sendRecords,
  uploadDescription,
  expirationOptions,
  closeDetails: closeSent,
  copySentRecordCode,
  copySentRecordLink,
  copySentRecordWgetCommand,
  deleteRecord: deleteSent,
  getQRCodeValue,
  handleFileSelected,
  handleFilesSelected,
  handlePaste,
  handleSubmit,
  toggleDrawer: toggleSent,
  viewDetails: viewSent
} = useSendFlow()
let appearance: ReturnType<typeof mountGlass> | undefined
const reducedMotion = matchMedia('(prefers-reduced-motion: reduce)')
// Sampled with Anime.js waapi.convertEase(eases.outBack(2.4), 20).
const rebound = CSS.supports('animation-timing-function', 'linear(0, 1)')
  ? 'linear(0, .2509, .4654, .646, .7952, .9156, 1.0098, 1.0803, 1.1296, 1.1603, 1.175, 1.1762, 1.1664, 1.1482, 1.1242, 1.0969, 1.0688, 1.0425, 1.0206, 1.0056, 1)'
  : 'cubic-bezier(.2, 1.6, .4, 1)'
function feedback(target: Element | undefined, transform: string[], delay = 0, easing = rebound) {
  if (!target || reducedMotion.matches) return
  for (const animation of target.getAnimations()) {
    if (animation.id === 'field-feedback') animation.cancel()
  }
  target.animate({ transform }, { id: 'field-feedback', duration: 280, delay, easing })
}
function shake(input?: HTMLInputElement) {
  feedback(
    input?.parentElement ?? undefined,
    ['none', 'translateX(-4px)', 'translateX(3px)', 'translateX(-2px)', 'none'],
    0,
    'ease-out'
  )
}
function pulseField(event: Event) {
  feedback(event.currentTarget as Element, ['scale(.88)', 'none'])
}
function stepExpiry(direction: -1 | 1) {
  const input = expiryInput.value
  if (!input) return
  if (direction === 1) input.stepUp()
  else input.stepDown()
  input.dispatchEvent(new Event('input', { bubbles: true }))
}
// All input paths (typing, paste and the on-screen keypad) update the same code.
watch(
  code,
  (value, previous) => {
    if (sending.value || isWorking.value) return
    const slots = pickupInput.value?.parentElement?.querySelectorAll('span')
    slots?.forEach((slot, index) => {
      if (value[index] === previous[index]) return
      if (value[index]) {
        feedback(
          slot,
          ['translateY(4px) scale(.88)', 'none'],
          value.length > previous.length + 1 ? index * 32 : 0
        )
      } else if (previous.length - value.length === 1) {
        feedback(slot, ['scale(.94)', 'none'])
      }
    })
  },
  { flush: 'post' }
)
function go(send: boolean) {
  appearance?.expand()
  if (send !== sending.value) void router.push(send ? ROUTES.SEND : ROUTES.HOME)
}
function typeCode(event: Event) {
  quietFocus.value = false
  const input = event.target as HTMLInputElement
  input.value = input.value
    .replace(/[^a-z0-9]/gi, '')
    .toUpperCase()
    .slice(0, 5)
  code.value = input.value
}
function insertCode(text: string) {
  if (isWorking.value) return
  const match = text.match(/(?:^|[^a-z0-9])([a-z0-9]{5})(?![a-z0-9])/i)
  if (match) code.value = match[1].toUpperCase()
  else {
    shake(pickupInput.value)
    appearance?.say('没有找到 5 位取件码')
  }
}
function pasteCode(e: ClipboardEvent) {
  quietFocus.value = false
  insertCode(e.clipboardData?.getData('text') || '')
}
async function clipboard() {
  try {
    insertCode(await readClipboardText())
  } catch {
    appearance?.say('请在输入框内粘贴取件码')
    pickupInput.value?.focus()
  }
}
function retrieve() {
  quietFocus.value = false
  if (isWorking.value) return
  if (code.value.length !== 5) {
    shake(pickupInput.value)
    appearance?.say('请输入完整的 5 位取件码')
    pickupInput.value?.focus()
    return
  }
  void submitCode()
}
async function choose(files?: FileList | null) {
  if (!files?.length || isSubmitting.value || guestUploadBlocked.value) return
  selectedFile.value = null
  selectedFiles.value = []
  sendType.value = 'file'
  if (files.length > 1) await handleFilesSelected(Array.from(files))
  else await handleFileSelected(files[0])
}
function pick(event: Event) {
  const input = event.target as HTMLInputElement
  void choose(input.files)
  input.value = ''
}
function drop(e: DragEvent) {
  dragging.value = false
  void choose(e.dataTransfer?.files)
}
function pastePayload(e: ClipboardEvent) {
  if (isSubmitting.value || guestUploadBlocked.value || e.target instanceof HTMLInputElement) return
  if (e.clipboardData?.files.length) {
    e.preventDefault()
    void choose(e.clipboardData.files)
  } else if (!(e.target instanceof HTMLTextAreaElement)) {
    e.preventDefault()
    void handlePaste(e)
  }
}
function enter() {
  padOpen.value = false
  showReceived.value = showSent.value = false
  closeDetails()
  closeSent()
  closeContentPreview()
  closeFilePreview()
  appearance?.expand()
  const query = route.query.code
  if (!sending.value && typeof query === 'string' && /^[a-z0-9]{5}$/i.test(query)) {
    code.value = query.toUpperCase()
    retrieve()
  }
}
onMounted(() => {
  appearance = mountGlass(root.value!, closeCard, (value: boolean) => {
    dark.value = value
  })
  enter()
  if (quietFocus.value) {
    if (document.activeElement === document.body) pickupInput.value?.focus({ preventScroll: true })
    quietFocus.value = document.activeElement === pickupInput.value
  }
})
watch(() => route.fullPath, enter)
onUnmounted(() => appearance?.destroy())
</script>
<style scoped src="./style.css"></style>
