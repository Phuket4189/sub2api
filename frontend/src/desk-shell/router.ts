import { createWebHistory } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { makeDeskRouter } from './navigation'

// The release prefix identifies assets only. The two document routes live at /admin.
export default makeDeskRouter(createWebHistory('/'), useAuthStore, path => location.assign(path))
