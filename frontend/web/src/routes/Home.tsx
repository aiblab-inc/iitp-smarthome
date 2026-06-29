// 홈 = 2-pane(chat 스파인 + 상시 기기 패널), 양방향 동기(§11-6). WS·디바이스 스토어는 셸(WSProvider) 소유.
import { ChatPane } from '../components/ChatPane';
import { DevicePane } from '../components/DevicePane';

export function Home() {
  return (
    <div className="home-2pane">
      <section className="home-chat"><ChatPane /></section>
      <section className="home-devices"><DevicePane /></section>
    </div>
  );
}
