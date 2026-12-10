<template>
  <section class="space-y-2 border-t border-gray-200 pt-3 text-sm dark:border-dark-700" :aria-label="title" data-audit-feed>
    <header class="flex flex-wrap items-center justify-between gap-2">
      <h3 class="font-semibold text-gray-900 dark:text-white">{{ title }}</h3>
      <button type="button" class="btn btn-secondary btn-sm" :aria-label="localText('刷新日志', 'Refresh log')" :title="localText('刷新日志', 'Refresh log')" :disabled="busy || locked" @click="load()"><Icon name="refresh" size="xs" /></button>
    </header>
    <form v-if="mode === 'overview'" class="grid gap-3 sm:grid-cols-3" @submit.prevent="apply">
      <label><span class="input-label">{{ localText('操作', 'Action') }}</span><select v-model="draft.action" name="action" class="input">
        <option value="">{{ localText('全部操作', 'All actions') }}</option><option v-for="(names, key) in actions" :key="key" :value="key">{{ names[language === 'zh' ? 0 : 1] }}</option>
      </select></label>
      <label><span class="input-label">{{ localText('账号记录 ID', 'Intake ID') }}</span><input v-model="draft.intake" name="intake_id" class="input" type="text" inputmode="numeric" pattern="[1-9][0-9]*" maxlength="16" /></label>
      <label><span class="input-label">{{ localText('结果', 'Result') }}</span><select v-model="draft.result" name="result" class="input">
        <option value="">{{ localText('全部结果', 'All results') }}</option><option v-for="key in countKeys" :key="key" :value="key">{{ countLabels[key] }}</option>
      </select></label>
      <label><span class="input-label">{{ localText('开始日期', 'From date') }} ({{ timeZone }})</span><input v-model="draft.from" type="date" name="from_date" :max="draft.to || '9999-12-31'" class="input" /></label>
      <label><span class="input-label">{{ localText('结束日期', 'To date') }} ({{ timeZone }})</span><input v-model="draft.to" type="date" name="to_date" :min="draft.from" max="9999-12-31" class="input" /></label>
      <div class="flex items-end gap-2"><button type="submit" class="btn btn-primary btn-sm" :disabled="locked">{{ localText('筛选', 'Apply filters') }}</button><button type="button" class="btn btn-secondary btn-sm" :disabled="locked" @click="clear">{{ localText('清空', 'Clear') }}</button></div>
      <p v-if="invalid" role="alert" class="text-red-600 sm:col-span-3">{{ localText('请核对账号记录 ID 和日期范围。', 'Check the intake ID and date range.') }}</p>
    </form>
    <p v-if="error" role="alert" class="text-red-600 dark:text-red-400">{{ error === 'permission' ? localText('没有查看日志的权限。', 'Permission required to view this log.') : localText('日志加载失败，请重试。', 'Log unavailable. Refresh to retry.') }}</p>
    <p v-else-if="!page" role="status">{{ localText('正在读取日志…', 'Loading log…') }}</p>
    <template v-if="page">
      <dl v-if="mode === 'overview'" :aria-label="localText('匹配的操作数', 'Matching operation counts')" class="flex flex-wrap gap-x-5 gap-y-1 tabular-nums">
        <div v-for="key in countKeys" :key="key" class="flex gap-1"><dt>{{ countLabels[key] }}</dt><dd class="font-semibold">{{ page.counts[key] }}</dd></div>
      </dl>
      <p v-if="!ordered.length" role="status" class="text-gray-500">{{ localText('暂无操作日志。', 'No operations recorded.') }}</p>
      <ol v-else ref="stream" tabindex="0" class="audit-stream" :aria-label="localText('按时间排列的操作日志', 'Chronological operation log')">
        <li v-for="event in ordered" :key="event.id"><time :datetime="new Date(event.at).toISOString()">[{{ stamp(event.at) }}]</time> <span :class="{ 'text-red-700 dark:text-red-400': event.status === 'failed' }">[{{ (event.code || (event.action === 'platform' ? event.status : event.action) || 'unknown').toLowerCase() }}]</span> {{ lineText(event) }} · {{ accountLabel?.(event.intake) || '#' + event.intake }}</li>
      </ol>
    </template>
  </section>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import Icon from '@/components/icons/Icon.vue'
import { actions, label, notes, readAudit, type AuditEvent, type Filter, type Counts } from './auditLog'

const props = withDefaults(defineProps<{ mode?: 'overview' | 'summary'; intakeId?: number; jobId?: string; locked?: boolean; accountLabel?: (id: number) => string | undefined }>(), { mode: 'overview' })
const { locale } = useI18n()
const language = computed(() => locale.value === 'zh' ? 'zh' : 'en')
const localText = (zh: string, en: string) => language.value === 'zh' ? zh : en
const title = computed(() => props.mode === 'overview' ? localText('操作日志总览', 'Operation log') : localText('操作流水', 'Operation history'))
const countKeys = ['success','failed','processing'] as const
const countLabels = computed(() => ({success:localText('成功','Successful'),failed:localText('失败','Failed'),processing:localText('处理中','Processing')}))
const page = ref<{counts:Counts}>(), ordered = shallowRef<AuditEvent[]>([]), stream = ref<HTMLOListElement>()
const error = ref<'permission'|'load'>(), busy = ref(false), timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
const formatter = new Intl.DateTimeFormat('sv-SE',{ timeZone, year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',second:'2-digit',hourCycle:'h23' })
const stamp = (at:number) => formatter.format(at).replace(/-/g,'/')
const lineText = (e:AuditEvent) => e.action === 'platform' ? notes(e,language.value) || label(e,language.value) : [label(e,language.value),notes(e,language.value)].filter(Boolean).join(' · ')
const blank = () => ({action:'' as NonNullable<Filter['action']>|'',intake:'',result:'' as NonNullable<Filter['result']>|'',from:'',to:''})
const draft=ref(blank()), applied=ref<Filter>({}), invalid=ref(false)
let active:AbortController|undefined, timer:ReturnType<typeof setInterval>|undefined
function apply(){
  const {action,intake,result,from,to}=draft.value
  invalid.value=!!((intake && (!/^[1-9]\d*$/.test(intake) || !Number.isSafeInteger(Number(intake)))) || (from && to && from>to))
  if(invalid.value)return
  applied.value={...(action&&{action}),...(intake&&{intake_id:Number(intake)}),...(result&&{result}),...(from&&{from_date:from}),...(to&&{to_date:to})}; restart()
}
function clear(){draft.value=blank();apply()}
async function load(){
  if(busy.value)return
  const req=new AbortController(); active=req; busy.value=true
  const filter={...applied.value,...(props.intakeId?{intake_id:props.intakeId}:{}),...(props.jobId?{job_id:props.jobId}:{})}
  // A result filter is mutable: a previously pending task may have finished.
  const cached=filter.result?[]:ordered.value
  const events=new Map(cached.map(e=>[e.id,e])); let before:number|undefined, counts:Counts|undefined
  try {
    for(;;){
      const batch=await readAudit(filter,before,req.signal); if(req.signal.aborted)return
      counts??=batch.counts
      const overlap=batch.events.some(e=>events.has(e.id)); for(const e of batch.events)events.set(e.id,e)
      if(!batch.next || (cached.length && overlap))break
      before=batch.next
    }
    const el=stream.value,follow=!el || el.scrollHeight-el.scrollTop-el.clientHeight<32
    ordered.value=Array.from(events.values()).sort((a,b)=>a.at-b.at || a.id-b.id);page.value={counts};error.value=undefined
    await nextTick();if(!req.signal.aborted && follow && stream.value)stream.value.scrollTop=stream.value.scrollHeight
  }catch(e){
    if(req.signal.aborted)return
    const err=e as {status?:number;response?:{status?:number}};error.value=[401,403].includes(err?.status??err?.response?.status??0)?'permission':'load'
    if(error.value==='permission'){page.value=undefined;ordered.value=[]}
  }finally{if(!req.signal.aborted)busy.value=false}
}
function restart(){active?.abort();busy.value=false;page.value=undefined;ordered.value=[];error.value=undefined;void load()}
watch(()=>[props.intakeId,props.jobId],restart,{immediate:true})
onMounted(()=>{timer=setInterval(()=>{if(!document.hidden && error.value!=='permission')void load()},5000)})
onBeforeUnmount(()=>{active?.abort();clearInterval(timer)})
</script>
<style scoped>
.audit-stream {max-height: min(51vh,38rem); overflow:auto; overscroll-behavior:contain; scrollbar-gutter: stable; border-block-start:1px solid #dce3e7; padding:.75rem .25rem; font: 500 0.82rem/1.65 ui-monospace,SFMono-Regular,Consolas,monospace; color:#41555e; overflow-wrap:anywhere;}
.audit-stream li {margin:0; padding:.12rem 0; white-space:pre-wrap;}
.audit-stream time {font-variant-numeric:tabular-nums;}
:global(.dark) .audit-stream {border-color:#38444d;color:#c1cbd1;}
@media(max-width:640px){.audit-stream{max-height:40dvh;font-size:.75rem;}}
</style>
