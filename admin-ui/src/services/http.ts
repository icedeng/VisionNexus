import axios from 'axios'
import type { ApiErrorBody } from '../types/api'

export const http = axios.create({
  baseURL: import.meta.env.VITE_API_BASE_URL || '/',
  timeout: 15000,
})

http.interceptors.request.use((config) => {
  const token = localStorage.getItem('visionnexus-token')
  if (token) config.headers.Authorization = `Bearer ${token}`
  return config
})

http.interceptors.response.use(
  (response) => response,
  (error) => {
    if (error?.response?.status === 401) {
      localStorage.removeItem('visionnexus-token')
      localStorage.removeItem('visionnexus-user')
      if (!window.location.hash.startsWith('#/login')) {
        const redirect = window.location.hash.replace(/^#/, '') || '/overview'
        window.location.hash = `#/login?${new URLSearchParams({ redirect })}`
      }
    }
    const body = error?.response?.data as ApiErrorBody | undefined
    if (body?.msg) error.message = body.msg
    return Promise.reject(error)
  },
)
