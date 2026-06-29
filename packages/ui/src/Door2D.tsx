import React from 'react';
import { Door } from './types';

export const Door2D = ({
  door,
  scale,
  mToPxX,
  mToPxY,
  isSelected,
  activeTab,
  onPointerDown,
  onClick,
}: {
  door: Door;
  scale: number;
  mToPxX: (x: number) => number;
  mToPxY: (y: number) => number;
  isSelected: boolean;
  activeTab: string;
  onPointerDown: (e: React.PointerEvent) => void;
  onClick: (e: React.MouseEvent) => void;
}) => {
  const widthPx = door.width * scale;
  const cx = mToPxX(door.x);
  const cy = mToPxY(door.y);
  
  return (
    <g
      transform={`translate(${cx}, ${cy}) rotate(${door.angle})`}
      style={{ cursor: activeTab === '2d-edit' ? 'move' : 'default' }}
      onPointerDown={onPointerDown}
      onClick={onClick}
    >
      {/* Interactive hover padding */}
      <circle r={widthPx + 8} fill="transparent" style={{ cursor: activeTab === '2d-edit' ? 'pointer' : 'default' }} />
      
      {door.type === 'swing' ? (
        <>
          {/* Opening Path Arc */}
          <path
            d={`M 0,0 A ${widthPx},${widthPx} 0 0,1 ${widthPx},-${widthPx}`}
            fill="none"
            stroke={isSelected ? '#a855f7' : 'rgba(255, 255, 255, 0.25)'}
            strokeWidth="1.5"
            strokeDasharray="3,3"
          />
          {/* Door Panel */}
          <line
            x1="0"
            y1="0"
            x2="0"
            y2={`-${widthPx}`}
            stroke={isSelected ? '#c084fc' : '#cbd5e1'}
            strokeWidth="3"
            strokeLinecap="round"
          />
          {/* Hinge Point */}
          <circle cx="0" cy="0" r="3.5" fill={isSelected ? '#a855f7' : '#64748b'} />
        </>
      ) : (
        <>
          {/* Sliding Guide Rail */}
          <line
            x1={`-${widthPx / 2}`}
            y1="0"
            x2={`${widthPx / 2}`}
            y2="0"
            stroke="rgba(255, 255, 255, 0.2)"
            strokeWidth="1"
          />
          {/* Sliding Panel */}
          <line
            x1={`-${widthPx / 2}`}
            y1="-3"
            x2={`${widthPx / 4}`}
            y2="-3"
            stroke={isSelected ? '#c084fc' : '#94a3b8'}
            strokeWidth="3"
            strokeLinecap="round"
          />
        </>
      )}
      
      <text
        x="12"
        y="12"
        className="editor-pin-label"
        style={{ fill: isSelected ? '#c084fc' : 'rgba(255, 255, 255, 0.4)', fontSize: '9px', pointerEvents: 'none' }}
      >
        {door.name}
      </text>
    </g>
  );
};
