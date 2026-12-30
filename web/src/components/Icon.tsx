import React from 'react'

export type IconName =
  | 'menu'
  | 'compress'
  | 'search'
  | 'home'
  | 'folder_open'
  | 'folder'
  | 'create_new_folder'
  | 'upload_file'
  | 'analytics'
  | 'cloud_upload'
  | 'download'
  | 'delete'
  | 'check_circle'
  | 'warning'
  | 'error'
  | 'verified'
  | 'description'
  | 'storage'
  | 'refresh'
  | 'arrow_back'
  | 'info'
  | 'bolt'

interface IconProps {
  name: IconName
  size?: number
  className?: string
}

export const Icon: React.FC<IconProps> = ({ name, size = 18, className = '' }) => {
  const common = {
    width: size,
    height: size,
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.9,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
    className: `iris-icon ${className}`.trim(),
    'aria-hidden': true,
  }

  switch (name) {
    case 'menu':
      return (
        <svg {...common}>
          <line x1="4" y1="6" x2="20" y2="6" />
          <line x1="4" y1="12" x2="20" y2="12" />
          <line x1="4" y1="18" x2="20" y2="18" />
        </svg>
      )
    case 'compress':
      return (
        <svg {...common}>
          <path d="M8 3v4H4" />
          <path d="M16 3v4h4" />
          <path d="M8 21v-4H4" />
          <path d="M16 21v-4h4" />
          <line x1="12" y1="7" x2="12" y2="17" />
        </svg>
      )
    case 'search':
      return (
        <svg {...common}>
          <circle cx="11" cy="11" r="7" />
          <line x1="16.5" y1="16.5" x2="21" y2="21" />
        </svg>
      )
    case 'home':
      return (
        <svg {...common}>
          <path d="M3 10.5L12 3l9 7.5" />
          <path d="M5 9.5V20h5v-6h4v6h5V9.5" />
        </svg>
      )
    case 'folder_open':
      return (
        <svg {...common}>
          <path d="M3 6a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v2H3V6z" />
          <path d="M3 10h19l-2 9H5l-2-9z" />
        </svg>
      )
    case 'folder':
      return (
        <svg {...common}>
          <path d="M3 6a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6z" />
        </svg>
      )
    case 'create_new_folder':
      return (
        <svg {...common}>
          <path d="M3 6a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6z" />
          <line x1="12" y1="10" x2="12" y2="16" />
          <line x1="9" y1="13" x2="15" y2="13" />
        </svg>
      )
    case 'upload_file':
    case 'cloud_upload':
      return (
        <svg {...common}>
          <path d="M12 16V7" />
          <path d="M8.5 10.5L12 7l3.5 3.5" />
          <path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-2" />
        </svg>
      )
    case 'analytics':
      return (
        <svg {...common}>
          <line x1="4" y1="20" x2="20" y2="20" />
          <rect x="6" y="11" width="3" height="6" />
          <rect x="11" y="7" width="3" height="10" />
          <rect x="16" y="4" width="3" height="13" />
        </svg>
      )
    case 'download':
      return (
        <svg {...common}>
          <path d="M12 4v11" />
          <path d="M8.5 11.5L12 15l3.5-3.5" />
          <path d="M4 18v2a1 1 0 0 0 1 1h14a1 1 0 0 0 1-1v-2" />
        </svg>
      )
    case 'delete':
      return (
        <svg {...common}>
          <polyline points="3 6 5 6 21 6" />
          <path d="M8 6V4h8v2" />
          <path d="M6 6l1 14a2 2 0 0 0 2 2h6a2 2 0 0 0 2-2l1-14" />
        </svg>
      )
    case 'check_circle':
    case 'verified':
      return (
        <svg {...common}>
          <circle cx="12" cy="12" r="9" />
          <polyline points="8.5 12.5 11 15 15.5 9.5" />
        </svg>
      )
    case 'warning':
      return (
        <svg {...common}>
          <path d="M12 3L2.5 19.5h19L12 3z" />
          <line x1="12" y1="9.5" x2="12" y2="14" />
          <circle cx="12" cy="17" r="0.6" fill="currentColor" />
        </svg>
      )
    case 'error':
      return (
        <svg {...common}>
          <circle cx="12" cy="12" r="9" />
          <line x1="15" y1="9" x2="9" y2="15" />
          <line x1="9" y1="9" x2="15" y2="15" />
        </svg>
      )
    case 'description':
      return (
        <svg {...common}>
          <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z" />
          <polyline points="14 3 14 8 19 8" />
          <line x1="9" y1="13" x2="15" y2="13" />
          <line x1="9" y1="17" x2="13" y2="17" />
        </svg>
      )
    case 'storage':
      return (
        <svg {...common}>
          <rect x="3" y="4" width="18" height="6" rx="1.5" />
          <rect x="3" y="14" width="18" height="6" rx="1.5" />
          <line x1="7" y1="7" x2="7.01" y2="7" />
          <line x1="7" y1="17" x2="7.01" y2="17" />
        </svg>
      )
    case 'refresh':
      return (
        <svg {...common}>
          <polyline points="23 4 23 10 17 10" />
          <path d="M20.5 15a8.5 8.5 0 1 1-2.2-9.5L23 10" />
        </svg>
      )
    case 'arrow_back':
      return (
        <svg {...common}>
          <line x1="19" y1="12" x2="5" y2="12" />
          <polyline points="12 19 5 12 12 5" />
        </svg>
      )
    case 'info':
      return (
        <svg {...common}>
          <circle cx="12" cy="12" r="9" />
          <line x1="12" y1="11" x2="12" y2="16" />
          <circle cx="12" cy="8" r="0.6" fill="currentColor" />
        </svg>
      )
    case 'bolt':
      return (
        <svg {...common}>
          <polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />
        </svg>
      )
  }
}

