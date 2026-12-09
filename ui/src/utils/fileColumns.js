import { h } from 'vue'
import { ElButton, ElCheckbox, ElDropdown, ElDropdownItem, ElDropdownMenu } from 'element-plus'
import { NumberUtils, TimeUtils, PathUtils } from '@/utils'
import { downloadWithTicket } from '@/utils/download'
import { keyNav } from '@/utils/a11y'
import { isPreviewable } from '@/config/preview'

// 是否为目录（统一兼容 dir/directory 两种类型标识）
export const isDir = (row) => row.type === 'dir' || row.type === 'directory'

// 获取文件类型图标类名
export const getFileIconClass = (row) => {
  if (isDir(row)) return 'icon-filetype-folder'
  const ext = row.name?.split('.').pop()?.toLowerCase() || ''
  return `icon-filetype-${ext}`
}

// 格式化文件大小
export const formatSize = (bytes) => bytes === 0 ? '-' : NumberUtils.formatFileSize(bytes)

// 判断文件是否可预览
export const canPreview = (row) => {
  if (isDir(row)) return false
  return isPreviewable(row.name)
}

// 对路径的每段分别编码，避免斜杠被编码
export const encodePath = (path) => {
  return path.split('/').filter(Boolean).map(p => encodeURIComponent(p)).join('/')
}

// 目录跳转地址：hash 路由下 `#/files/<路径>`，用于 <a href>，
// 使浏览器悬停可显示目标地址、右键可直接「复制链接地址」。
const dirHref = (dirPath) => '#/files/' + PathUtils.encodeFilePath(dirPath)

// 文件地址：统一下载地址（免票据即可访问，便于右键复制 / 外部工具使用）；
// 可预览文件的点击行为仍由 onClick 接管，不依赖该 href。
const fileHref = (path) => `/download/${PathUtils.encodeFilePath(path)}`

/**
 * 构建文件列表 el-table-v2 列定义（Home 与后台共用的唯一实现）。
 * 渲染器依赖调用方注入的回调/响应式值；传入 adminDownloadHref 视为后台模式，
 * 否则为前台浏览模式。列顺序、宽度、对齐、文案与图标 class 均与两侧原实现保持一致。
 */
export function buildFileColumns({
  // 后台模式
  isAtRoot, checkedRowKeys, isAllSelected, isIndeterminate,
  toggleSelectAll, handleSingleCheck, router,
  adminDownloadHref, handleDelete, openDownloadRecords,
  // 两侧共用
  highlightKeyword, previewFile,
  isSearching, searchCompleted, navigateToDir,
  openMoveModal, openNotesEditor,
  // 前台模式
  latestVersionPaths, refreshListDebounced,
  openDepTree, openRenameModal, handleDeleteRow
} = {}) {
  const isAdmin = typeof adminDownloadHref === 'function'
  const highlight = highlightKeyword || ((text) => text)
  // 搜索态（结果可能来自任意目录，操作不依赖当前所在目录）
  const isSearchMode = () => Boolean(isSearching?.value || searchCompleted?.value)

  // 文件名单元格
  const renderFileNameCell = (row) => {
    const iconClass = `icon-filetype ${getFileIconClass(row)}`
    const dir = isDir(row)
    const dirPath = row.path
    const previewable = canPreview(row)
    const segments = (row.path || '').split('/').filter(Boolean)
    const pathFileName = segments[segments.length - 1] || ''
    const pathSegments = segments.slice(0, -1)
    const title = isAdmin ? row.name : pathFileName
    const downloadHref = isAdmin ? adminDownloadHref(row.path) : fileHref(row.path)
    const isLatest = !isAdmin && (latestVersionPaths?.value?.has(row.path) ?? false)

    const renderIcon = () => h('div', { class: 'file-icon-wrapper' }, [
      h('span', { class: iconClass }),
      previewable && !dir ? h('span', { class: 'preview-icon' }) : null
    ])

    // 文件链接（normal 模式前台带 latest 样式，搜索模式不带）
    const renderFileAnchor = (text, useLatest) => {
      const cls = !isAdmin && useLatest && isLatest ? 'file-link latest-version' : 'file-link'
      const href = isAdmin ? (previewable ? undefined : downloadHref) : downloadHref
      const onClick = isAdmin
        ? (e) => {
          if (previewable) {
            e.preventDefault()
            previewFile(row)
            return
          }
          e.preventDefault()
          downloadWithTicket(downloadHref)
        }
        : (e) => {
          if (previewable) {
            e.preventDefault()
            previewFile(row)
            return
          }
          // 非预览：换一次性票据后新标签原生下载（登录凭证不放 URL，故不能直接 href）
          e.preventDefault()
          downloadWithTicket(downloadHref)
            .then(() => refreshListDebounced?.())
        }
      return h('a', { href, class: cls, onClick }, text)
    }

    // 直接浏览模式（不显示路径）
    const renderNormalMode = () => [
      renderIcon(),
      dir
        ? h('a', isAdmin
          ? {
            class: 'file-link dir-link',
            tabindex: '0',
            onKeydown: keyNav(() => router.push('/admin/files/' + encodePath(dirPath))),
            onClick: (e) => {
              e.preventDefault()
              router.push('/admin/files/' + encodePath(dirPath))
            }
          }
          : {
            href: dirHref(dirPath),
            class: 'file-link',
            tabindex: '0',
            onKeydown: keyNav(navigateToDir, dirPath),
            onClick: (e) => {
              e.preventDefault()
              navigateToDir(dirPath)
            }
          }, isAdmin ? highlight(row.name) : highlight(pathFileName))
        : renderFileAnchor(isAdmin ? highlight(row.name) : highlight(pathFileName), true)
    ]

    // 搜索结果模式（显示完整路径）
    const renderSearchMode = () => [
      renderIcon(),
      h('span', { class: 'file-path-content' }, [
        ...pathSegments.map((seg, idx) => {
          const segPath = '/' + pathSegments.slice(0, idx + 1).join('/')
          return [
            h('a', isAdmin
              ? {
                class: 'path-segment',
                tabindex: '0',
                onKeydown: keyNav(navigateToDir, segPath),
                onClick: (e) => {
                  e.preventDefault()
                  e.stopPropagation()
                  navigateToDir(segPath)
                }
              }
              : {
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
        dir
          ? h('a', isAdmin
            ? {
              class: 'file-link dir-link',
              tabindex: '0',
              onKeydown: keyNav(navigateToDir, dirPath),
              onClick: (e) => {
                e.preventDefault()
                navigateToDir(dirPath)
              }
            }
            : {
              href: dirHref(dirPath),
              class: 'file-link',
              tabindex: '0',
              onKeydown: keyNav(navigateToDir, dirPath),
              onClick: (e) => {
                e.preventDefault()
                navigateToDir(dirPath)
              }
            }, highlight(pathFileName))
          : renderFileAnchor(highlight(pathFileName), false)
      ])
    ]

    return h('div', {
      class: 'file-name-cell',
      title
    }, isSearching.value || searchCompleted.value ? renderSearchMode() : renderNormalMode())
  }

  const selectionColumn = {
    key: 'selection',
    width: 40,
    headerCellRenderer: () => h(ElCheckbox, {
      modelValue: isAllSelected.value,
      indeterminate: isIndeterminate.value,
      // 仅根目录浏览态禁用勾选；搜索结果不受当前目录限制
      disabled: isAtRoot.value && !isSearchMode(),
      onChange: (val) => toggleSelectAll(val)
    }),
    cellRenderer: ({ rowData: row }) => h(ElCheckbox, {
      modelValue: checkedRowKeys.value.includes(row.path),
      disabled: isAtRoot.value && !isSearchMode(),
      onChange: (val) => handleSingleCheck(row, val)
    })
  }

  const nameColumn = {
    title: '文件名',
    key: 'name',
    minWidth: 240,
    flexGrow: 1,
    ...(isAdmin ? {} : { sortable: true, sortBy: 'name' }),
    cellRenderer: ({ rowData: row }) => renderFileNameCell(row)
  }

  const sizeColumn = {
    title: '大小', key: 'size', width: isAdmin ? 150 : 140,
    cellRenderer: ({ rowData: row }) => formatSize(row.size)
  }

  const modifiedTimeColumn = {
    title: '修改时间', key: 'modified_time', width: 200,
    ...(isAdmin ? {} : { sortable: true, sortBy: 'modified_time' }),
    cellRenderer: ({ rowData: row }) => {
      const text = TimeUtils.formatDateTime(row.modified_time)
      if (TimeUtils.isRecent24h(row.modified_time)) {
        return h('span', { class: 'recent-time', title: '近 24 小时内有更新' }, text)
      }
      return text
    }
  }

  const homeDownloadCountColumn = {
    title: '下载次数', key: 'download_count', width: 110, sortable: true, sortBy: 'download_count',
    cellRenderer: ({ rowData: row }) => isDir(row) ? '' : ((row.download_count || 0) > 0 ? row.download_count : '-')
  }

  const adminDownloadCountColumn = {
    // 下载次数：口径为 operation_records 中 dl_counted=1 的记录数，点击数字查看明细分页
    title: '下载次数',
    key: 'download_count',
    width: 100,
    cellRenderer: ({ rowData: row }) => {
      if (isDir(row)) return '-'
      const count = Number(row.download_count || 0)
      if (count <= 0) return '0'
      const open = () => openDownloadRecords?.(row)
      return h('a', {
        class: 'download-count-link',
        role: 'button',
        tabindex: '0',
        onKeydown: keyNav(open),
        onClick: (e) => {
          e.preventDefault()
          open()
        }
      }, String(count))
    }
  }

  const uploaderIpColumn = {
    // 上传者IP：仅管理员接口返回；手动放入存储目录/扫描入库的文件没有记录，留空
    title: '上传 IP',
    key: 'uploader_ip',
    width: 140,
    cellRenderer: ({ rowData: row }) => row.uploader_ip || ''
  }

  const notesColumn = {
    title: '备注', key: 'notes', width: 150,
    cellRenderer: ({ rowData: row }) => h(ElButton, {
      size: 'small', link: true,
      class: ['notes-link', { 'is-empty': !row.notes }],
      title: row.notes || '',
      onClick: () => openNotesEditor(row)
    }, () => h('span', { class: 'notes-text' }, row.notes || '添加备注'))
  }

  const homeActionsColumn = {
    title: '操作', key: 'actions', width: 200,
    cellRenderer: ({ rowData: row }) => {
      const dir = isDir(row)
      // 默认只展示依赖操作；其余有权限的操作收进「更多」下拉菜单
      const extraActions = []
      if (!dir && row.can_rename && openRenameModal) {
        extraActions.push({ label: '重命名', onClick: () => openRenameModal(row) })
      }
      if (!dir && row.can_move && openMoveModal) {
        extraActions.push({ label: '移动', onClick: () => openMoveModal(row) })
      }
      if (row.can_delete && handleDeleteRow) {
        extraActions.push({ label: '删除', danger: true, onClick: () => handleDeleteRow(row) })
      }

      const children = []
      if (!dir) {
        const count = row.dependency_count || 0
        children.push(h(ElButton, { size: 'small', link: true, onClick: () => openDepTree?.(row) },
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

  const adminActionsColumn = {
    title: '操作',
    key: 'actions',
    width: 200,
    cellRenderer: ({ rowData: row }) => {
      // 根目录浏览态不显示操作按钮（根目录本身不可操作）；搜索结果照常展示
      if (isAtRoot.value && !isSearchMode()) {
        return null
      }
      return h('div', { class: 'action-buttons' }, [
        h(ElButton, { size: 'small', link: true, onClick: () => openMoveModal(row) }, () => '移动/重命名'),
        h(ElButton, { size: 'small', link: true, type: 'danger', onClick: () => handleDelete(row) }, () => '删除')
      ])
    }
  }

  if (isAdmin) {
    return [
      selectionColumn,
      nameColumn,
      sizeColumn,
      adminDownloadCountColumn,
      uploaderIpColumn,
      modifiedTimeColumn,
      notesColumn,
      adminActionsColumn
    ]
  }
  return [
    nameColumn,
    sizeColumn,
    modifiedTimeColumn,
    homeDownloadCountColumn,
    notesColumn,
    homeActionsColumn
  ]
}
