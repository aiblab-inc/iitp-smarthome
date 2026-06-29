// 공유 DeviceCardView 소비(2026-06-30 §2-B 추출). web 로컬 타입명/컴포넌트명 보존 어댑터.
import { DeviceCardView, type DeviceCardModel } from '@omnihub/ui';
export type AssignedDevice = DeviceCardModel;
export const DeviceCard = DeviceCardView;
