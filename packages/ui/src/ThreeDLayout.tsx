import React, { useMemo } from 'react';
import * as THREE from 'three';
import '@react-three/fiber';
import { CartesianData } from './types';
import { getDeviceRoomId } from './utils';

export const ThreeDLayout = ({ 
  data, 
  onDeviceToggle 
}: { 
  data: CartesianData; 
  onDeviceToggle: (id: string) => void;
}) => {
  // Convert 2D room polygons to 3D extruded floor shapes
  const roomShapes = useMemo(() => {
    return data.rooms.map(room => {
      const shape = new THREE.Shape();
      const coords = room.corners
        .map(pid => data.points[pid])
        .filter(Boolean);
      
      if (coords.length < 3) return null;

      shape.moveTo(coords[0].x, coords[0].y);
      for (let i = 1; i < coords.length; i++) {
        shape.lineTo(coords[i].x, coords[i].y);
      }
      shape.closePath();

      // Check if any light in this room is ON
      const xs = coords.map(c => c.x);
      const ys = coords.map(c => c.y);
      const hasActiveLight = data.devices.some(d => 
        d.type === 'light' && d.state === true && 
        d.x >= Math.min(...xs) && d.x <= Math.max(...xs) && d.y >= Math.min(...ys) && d.y <= Math.max(...ys)
      );

      return {
        id: room.id,
        name: room.name,
        shape,
        hasActiveLight
      };
    }).filter(Boolean);
  }, [data]);

  // Convert 2D walls to 3D Box meshes
  const walls = useMemo(() => {
    return data.walls.map(wall => {
      const from = data.points[wall.from];
      const to = data.points[wall.to];
      if (!from || !to) return null;

      const dx = to.x - from.x;
      const dy = to.y - from.y;
      const length = Math.sqrt(dx * dx + dy * dy);
      const angle = Math.atan2(dy, dx);
      const midX = (from.x + to.x) / 2;
      const midY = (from.y + to.y) / 2;

      return {
        id: wall.id,
        midX,
        midY,
        length,
        angle,
        thickness: wall.thickness,
        height: wall.height
      };
    }).filter(Boolean);
  }, [data]);

  return (
    <g>
      {/* 3D Room Floors */}
      {roomShapes.map(r => {
        if (!r) return null;
        return (
          <mesh 
            key={`floor-${r.id}`} 
            rotation={[-Math.PI / 2, 0, 0]} 
            position={[0, 0.005, 0]} 
            receiveShadow
          >
            <shapeGeometry args={[r.shape]} />
            <meshStandardMaterial 
              color={r.hasActiveLight ? '#381763' : '#141029'} 
              roughness={0.7} 
            />
          </mesh>
        );
      })}

      {/* 3D Walls */}
      {walls.map(w => {
        if (!w) return null;
        return (
          <mesh
            key={`wall-${w.id}`}
            position={[w.midX, w.height / 2, w.midY]}
            rotation={[0, -w.angle, 0]}
            castShadow
            receiveShadow
          >
            <boxGeometry args={[w.length, w.height, w.thickness]} />
            <meshPhysicalMaterial 
              color="#581c87" 
              transmission={0.3} 
              opacity={0.8}
              transparent
              roughness={0.2}
              thickness={w.thickness}
            />
          </mesh>
        );
      })}

      {/* 3D Devices */}
      {data.devices.map(dev => {
        const isActive = dev.state === true || dev.type === 'sensor' || dev.state === 'UNLOCKED' || (typeof dev.state === 'string' && !dev.state.includes('LOCKED'));
        
        // Check if the device is mapped to a room
        const roomId = getDeviceRoomId(dev.x, dev.y, data.rooms, data.points);
        const isUnmapped = !roomId;
        
        // Dynamic colors based on device type group
        let color = '#475569'; // Grey (Default/Generic)
        if (isUnmapped) {
          color = '#ef4444'; // Red (Warning)
        } else if (isActive) {
          if (['bulb', 'light', 'switch', 'plug'].includes(dev.type)) {
            color = '#eab308'; // Yellow (Lights)
          } else if (['lock', 'doorbell', 'camera'].includes(dev.type)) {
            color = '#10b981'; // Green (Security/Access)
          } else if (['thermometer', 'humidity', 'thermostat', 'sensor', 'co2', 'leak', 'smoke', 'light-sensor'].includes(dev.type)) {
            color = '#06b6d4'; // Cyan (Sensors/Climate)
          } else if (['ac', 'fan', 'air', 'heater'].includes(dev.type)) {
            color = '#3b82f6'; // Blue (HVAC)
          } else {
            color = '#a855f7'; // Purple (Appliances/Other)
          }
        }

        return (
          <group key={`dev3d-${dev.id}`} position={[dev.x, 0.5, dev.y]}>
            {/* Main Device Sphere */}
            <mesh onClick={() => onDeviceToggle(dev.id)}>
              <sphereGeometry args={[0.2, 16, 16]} />
              <meshStandardMaterial 
                color={color} 
                emissive={color} 
                emissiveIntensity={isUnmapped ? 1.2 : (isActive ? 0.8 : 0)} 
                roughness={0.2}
              />
            </mesh>
            {/* Floating text name tag */}
            <gridHelper args={[0.1, 1]} position={[0, -0.4, 0]} />
          </group>
        );
      })}

      {/* 3D Doors */}
      {(data.doors || []).map(door => {
        const openAngle = door.type === 'swing' ? -Math.PI / 4 : 0;
        
        return (
          <group key={`door3d-${door.id}`} position={[door.x, 0, door.y]} rotation={[0, -door.angle * Math.PI / 180, 0]}>
            {/* Door Frame */}
            <mesh position={[0, 1.05, 0]}>
              <boxGeometry args={[0.08, 2.1, 0.12]} />
              <meshStandardMaterial color="#334155" roughness={0.5} />
            </mesh>
            <mesh position={[door.width, 1.05, 0]}>
              <boxGeometry args={[0.08, 2.1, 0.12]} />
              <meshStandardMaterial color="#334155" roughness={0.5} />
            </mesh>
            <mesh position={[door.width / 2, 2.1, 0]}>
              <boxGeometry args={[door.width + 0.08, 0.08, 0.12]} />
              <meshStandardMaterial color="#334155" roughness={0.5} />
            </mesh>
            
            {/* Door Panel */}
            {door.type === 'swing' ? (
              <group rotation={[0, openAngle, 0]}>
                <mesh position={[0, 1.0, -door.width / 2]}>
                  <boxGeometry args={[0.03, 2.0, door.width]} />
                  <meshPhysicalMaterial 
                    color="#78350f" 
                    roughness={0.4} 
                    clearcoat={0.3}
                  />
                </mesh>
              </group>
            ) : (
              <mesh position={[door.width / 3, 1.0, -0.02]}>
                <boxGeometry args={[door.width, 2.0, 0.03]} />
                <meshPhysicalMaterial 
                  color="#1e293b" 
                  transmission={0.6}
                  opacity={0.8}
                  transparent
                  roughness={0.2}
                />
              </mesh>
            )}
          </group>
        );
      })}
    </g>
  );
};
