<template>
  <form v-if="available" class="card space-y-4 p-6" @submit.prevent="save">
    <h2 class="text-lg font-semibold">{{ t('profile.moderationNotify.title') }}</h2>
    <div>
      <label class="input-label" for="moderation-notification-channel">{{ t('profile.moderationNotify.channel') }}</label>
      <select id="moderation-notification-channel" v-model="channel" class="input" @change="resetDestination">
        <option value="email">{{ t('profile.moderationNotify.email') }}</option>
        <option value="webhook">Webhook</option>
        <option value="bark">Bark</option>
        <option value="gotify">Gotify</option>
        <option value="off">{{ t('profile.moderationNotify.off') }}</option>
      </select>
    </div>
    <p v-if="showDestination && channel === savedChannel" class="text-sm text-gray-500 dark:text-gray-400">{{ t('profile.moderationNotify.updateHint') }}</p>
    <div v-if="showDestination">
      <label class="input-label" for="moderation-notification-url">{{ t('profile.moderationNotify.url') }}</label>
      <input id="moderation-notification-url" v-model.trim="url" class="input" type="url"
        :placeholder="channel === 'bark' ? 'https://api.day.app' : 'https://'" :required="channel !== 'bark'" />
    </div>
    <div v-if="channel === 'bark' || channel === 'gotify'">
      <label class="input-label" for="moderation-notification-token">{{ t('profile.moderationNotify.token') }}</label>
      <input id="moderation-notification-token" v-model.trim="token" class="input" type="password" autocomplete="new-password" required />
    </div>
    <button type="submit" class="btn btn-primary" :disabled="saving">{{ t('profile.moderationNotify.save') }}</button>
  </form>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiClient } from '@/api/client'
import { useAppStore } from '@/stores/app'

type Channel = 'email' | 'webhook' | 'bark' | 'gotify' | 'off'
const endpoint = '/user/session-moderation/notification'
const { t } = useI18n()
const appStore = useAppStore()
const available = ref(false)
const saving = ref(false)
const channel = ref<Channel>('email')
const savedChannel = ref<Channel>('email')
const url = ref('')
const token = ref('')
const showDestination = computed(() => channel.value !== 'email' && channel.value !== 'off')

onMounted(async () => {
  try {
    const { data } = await apiClient.get<{ channel: Channel }>(endpoint)
    channel.value = savedChannel.value = data.channel
    available.value = true
  } catch {
    available.value = false
  }
})

function resetDestination() {
  url.value = ''
  token.value = ''
}

async function save() {
  saving.value = true
  try {
    const { data } = await apiClient.put<{ channel: Channel }>(endpoint, { channel: channel.value, url: url.value, token: token.value })
    channel.value = savedChannel.value = data.channel
    resetDestination()
    appStore.showSuccess(t('profile.moderationNotify.saved'))
  } catch {
    appStore.showError(t('profile.moderationNotify.failed'))
  } finally {
    saving.value = false
  }
}
</script>
