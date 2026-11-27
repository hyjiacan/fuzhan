import { h } from 'vue'
import { ElButton, ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import { NumberUtils, TimeUtils, PathUtils } from '@/utils'
import { downloadWithTicket, TicketMode } from '@/utils/download'
import { keyNav } from '@/utils/a11y'
import { isPreviewable } from '@/config/preview'
import { highlightKeyword } from './highlight'

const isDir = (row) => row.type === 'dir' || row.type === 'directory'

const getFileIconClass = (row) => {
  if (isDir(row)) return 'icon-filetype-folder'
  const ext = row.name?.split('.').pop()?.toLowerCase() || ''
  return `icon-filetype-${ext}`
}

const canPreview = (row) => {
  if (isDir(row)) return false
  return isPreviewable(row.name)
}

const formatSize = (bytes) => bytes === 0 ? '-' : NumberUtils.formatFileSize(bytes)

// 目录跳转地址：hash 路由下 `#/files/<路径>`，用于 <a href>，
// 使浏览器悬停可显示目标地址、右键可直接「复制链接地址」。
const dirHref = (dirPath) => '#/files/' + PathUtils.encodeFilePath(dirPath)

// 文件地址：统一下载地址（免票据即可访问，便于右键复制 / 外部工具使用）；
// 可预览文件的点击行为仍由 onClick 接管，不依赖该 href。
const fileHref = (path) => `/download/${PathUtils.encodeFilePath(path)}`

// 构建文件列表 el-table-v2 列定义
export function createColumns(ctx) {
  const {
    latestVersionPaths,
    isSearching,
    searchCompleted,
    searchQuery,
    navigateToDir,
    previewFile,
    openNotesEditor,
    openDepTree,
    openRenameModal,
    openMoveModal,
    handleDeleteRow,
    refreshListDebounced
  } = ctx

  // 文件名单元格（复用搜索高亮逻辑）
  const renderFileNameCell = (row) => {
    const iconClass = `icon-filetype ${getFileIconClass(row)}`
    const isLatest = latestVersionPaths.value.has(row.path)
    const dirPath = row.path
    const downloadFullPath = row.path
    const isPreview = canPreview(row)
    const fullPath = row.path || ''
    const segments = fullPath.split('/').filter(Boolean)
    const fileName = segments[segments.length - 1] || ''
    const pathSegments = segments.slice(0, -1)
    const highlight = (text) => highlightKeyword(text, searchQuery.value, isSearching.value || searchCompleted.value)

    // 直接浏览模式（不显示路径）
    const renderNormalMode = () => [
      h('div', { class: 'file-icon-wrapper' }, [
        h('span', { class: iconClass }),
        isPreview && !isDir(row) ? h('span', { class: 'preview-icon' }) : null
      ]),
      isDir(row)
        ? h('a', {
          href: dirHref(dirPath),
          class: 'file-link',
          tabindex: '0',
          onKeydown: keyNav(navigateToDir, dirPath),
          onClick: (e) => {
            e.preventDefault()
            navigateToDir(dirPath)
          }
        }, highlight(fileName))
        : h('a', {
          href: fileHref(downloadFullPath),
          class: isLatest ? 'file-link latest-version' : 'file-link',
          onClick: (e) => {
            if (isPreview) {
              e.preventDefault()
              previewFile(row)
              return
            }
            // 非预览：换一次性票据后新标签原生下载（登录凭证不放 URL，故不能直接 href）
            e.preventDefault()
            downloadWithTicket(`/download/${PathUtils.encodeFilePath(downloadFullPath)}`)
              .then(() => refreshListDebounced())
          }
        }, highlight(fileName))
    ]

    // 搜索结果模式（显示完整路径）
    const renderSearchMode = () => [
      h('div', { class: 'file-icon-wrapper' }, [
        h('span', { class: iconClass }),
        isPreview && !isDir(row) ? h('span', { class: 'preview-icon' }) : null
      ]),
      h('span', { class: 'file-path-content' }, [
        ...pathSegments.map((seg, idx) => {
          const segPath = '/' + pathSegments.slice(0, idx + 1).join('/')
          return [
            h('a', {
              href: dirHref(segPath),
              class: 'path-segment',
              tabindex: '0',
              onKeydown: keyNav(navigateToDir, segPath),
              onClick: (e) => {
                e.preventDefault()
                e.stopPropagation()
                navigateToDir(segPath)
              }
            }, highlight(seg)),
            '/'
          ]
        }).flat(),
        isDir(row)
          ? h('a', {
            href: dirHref(dirPath),
            class: 'file-link',
            tabindex: '0',
            onKeydown: keyNav(navigateToDir, dirPath),
            onClick: (e) => {
              e.preventDefault()
              navigateToDir(dirPath)
            }
          }, highlight(fileName))
          : h('a', {
            href: fileHref(downloadFullPath),
            class: 'file-link',
            onClick: (e) => {
              if (isPreview) {
                e.preventDefault()
                previewFile(row)
                return
              }
              e.preventDefault()
              downloadWithTicket(`/download/${PathUtils.encodeFilePath(downloadFullPath)}`)
                .then(() => refreshListDebounced())
            }
          }, highlight(fileName))
      ])
    ]

    return h('div', {
      class: 'file-name-cell',
      title: fileName
    }, isSearching.value || searchCompleted.value ? renderSearchMode() : renderNormalMode())
  }

  return [
    {
      title: '文件名',
      key: 'name',
      minWidth: 240,
      flexGrow: 1,
      sortable: true,
      sortBy: 'name',
      cellRenderer: ({ rowData: row }) => renderFileNameCell(row)
    },
    {
      title: '大小', key: 'size', width: 140,
      cellRenderer: ({ rowData: row }) => formatSize(row.size)
    },
    {
      title: '修改时间', key: 'modified_time', width: 200, sortable: true, sortBy: 'modified_time',
      cellRenderer: ({ rowData: row }) => {
        const text = TimeUtils.formatDateTime(row.modified_time)
        if (TimeUtils.isRecent24h(row.modified_time)) {
          return h('span', { class: 'recent-time', title: '近 24 小时内有更新' }, text)
        }
        return text
      }
    },
    {
      title: '下载次数', key: 'download_count', width: 110, sortable: true, sortBy: 'download_count',
      cellRenderer: ({ rowData: row }) => isDir(row) ? '' : ((row.download_count || 0) > 0 ? row.download_count : '-')
    },
    {
      title: '备注', key: 'notes', width: 150,
      cellRenderer: ({ rowData: row }) => h(ElButton, {
        size: 'small', link: true,
        class: ['notes-link', { 'is-empty': !row.notes }],
        title: row.notes || '',
        onClick: () => openNotesEditor(row)
      }, () => h('span', { class: 'notes-text' }, row.notes || '添加备注'))
    },
    {
      title: '操作', key: 'actions', width: 200,
      cellRenderer: ({ rowData: row }) => {
        const dir = isDir(row)
        // 默认只展示依赖操作；其余有权限的操作收进「更多」下拉菜单
        const extraActions = []
        if (!dir && row.can_rename) {
          extraActions.push({ label: '重命名', onClick: () => openRenameModal(row) })
        }
        if (!dir && row.can_move) {
          extraActions.push({ label: '移动', onClick: () => openMoveModal(row) })
        }
        if (row.can_delete) {
          extraActions.push({ label: '删除', danger: true, onClick: () => handleDeleteRow(row) })
        }

        const children = []
        if (!dir) {
          const count = row.dependency_count || 0
          children.push(h(ElButton, { size: 'small', link: true, onClick: () => openDepTree(row) },
            () => (count > 0 ? `依赖 (${count})` : '依赖')))
        }
        if (extraActions.length > 0) {
          const handlers = {}
          const items = extraActions.map((action, index) => {
            const command = String(index)
            handlers[command] = action
            return h(ElDropdownItem, {
              command,
              class: action.danger ? 'row-action-dropdown-item--danger' : ''
            }, () => action.label)
          })
          children.push(h(ElDropdown, {
            trigger: 'click',
            onCommand: (command) => handlers[command]?.onClick()
          }, {
            default: () => h(ElButton, { size: 'small', link: true }, () => '更多'),
            dropdown: () => h(ElDropdownMenu, null, () => items)
          }))
        }
        if (children.length === 0) return null
        return h('div', { class: 'row-actions' }, children)
      }
    }
  ]
}