// 홈 = 2-pane(chat 스파인 + 상시 기기 패널), 양방향 동기(§11-6). WS·디바이스 스토어는 셸(WSProvider) 소유.
// 기기 패널 상단 = 확장 glance 위젯 스트립(D32 §11-5-ui — home_widget 선언 확장, 클릭=/ext/{name}).
import { ChatPane } from '../components/ChatPane';
import { DevicePane } from '../components/DevicePane';
import { ExtGlanceRow } from '../components/ExtGlanceRow';

export function Home() {
  return (
    <div className="home-2pane">
      <section className="home-chat"><ChatPane /></section>
      <section className="home-devices">
        <ExtGlanceRow />
        <DevicePane />
      </section>
    </div>
  );
}
