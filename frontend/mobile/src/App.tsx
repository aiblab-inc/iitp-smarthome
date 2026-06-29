import React, { useState, useEffect } from 'react';
import ReactDOM from 'react-dom/client';
import './App.css';

function MobileApp() {
  const [activeTab, setActiveTab] = useState<'home' | 'chat' | 'settings'>('home');
  const [now, setNow] = useState(new Date());

  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), 1000);
    return () => clearInterval(timer);
  }, []);

  return (
    <div className="mobile-shell">
      {/* Status bar spacer for iOS/Android notches */}
      <div className="status-bar-spacer" />

      {/* Header */}
      <header className="mobile-header">
        <div className="brand">
          <span className="logo-dot" />
          <h1>OmniHub</h1>
        </div>
        <div className="time-badge">
          {now.toLocaleTimeString('ko-KR', { hour: '2-digit', minute: '2-digit', hour12: false })}
        </div>
      </header>

      {/* Main Content Area */}
      <main className="mobile-content">
        {activeTab === 'home' && (
          <div className="tab-home">
            <section className="welcome-banner">
              <h2>안녕하세요! 👋</h2>
              <p>오늘도 스마트한 우리 집 상태입니다.</p>
              <div className="summary-cards">
                <div className="summary-card">
                  <span className="card-emoji">🌡️</span>
                  <span className="card-label">실내 온도</span>
                  <span className="card-val">23.5°C</span>
                </div>
                <div className="summary-card">
                  <span className="card-emoji">💡</span>
                  <span className="card-label">켜진 조명</span>
                  <span className="card-val">2개</span>
                </div>
              </div>
            </section>

            <section className="rooms-section">
              <h3>공간 제어</h3>
              <div className="room-grid">
                {['거실', '안방', '주방', '침실 2', '욕실'].map((room, idx) => (
                  <div key={idx} className="room-card">
                    <h4>{room}</h4>
                    <span className="device-count">기기 {idx + 1}개</span>
                  </div>
                ))}
              </div>
            </section>
          </div>
        )}

        {activeTab === 'chat' && (
          <div className="tab-chat">
            <div className="chat-placeholder">
              <span className="chat-icon">🤖</span>
              <h3>스마트홈 AI 비서</h3>
              <p>기기 제어나 일상 대화를 나눠보세요.</p>
              <button className="mobile-action-btn">대화 시작하기</button>
            </div>
          </div>
        )}

        {activeTab === 'settings' && (
          <div className="tab-settings">
            <div className="settings-list">
              <div className="settings-item">
                <span>🔔 푸시 알림 설정</span>
                <span className="arrow">›</span>
              </div>
              <div className="settings-item">
                <span>🔐 스마트 보안 모드</span>
                <span className="arrow">›</span>
              </div>
              <div className="settings-item">
                <span>👤 세대원 관리</span>
                <span className="arrow">›</span>
              </div>
              <div className="settings-item">
                <span>ℹ️ 버전 정보</span>
                <span className="val">v0.0.0-dev</span>
              </div>
            </div>
          </div>
        )}
      </main>

      {/* Bottom Navigation Bar */}
      <nav className="mobile-nav">
        <button 
          className={`nav-item ${activeTab === 'home' ? 'active' : ''}`}
          onClick={() => setActiveTab('home')}
        >
          <span className="nav-icon">🏠</span>
          <span className="nav-label">홈</span>
        </button>
        <button 
          className={`nav-item ${activeTab === 'chat' ? 'active' : ''}`}
          onClick={() => setActiveTab('chat')}
        >
          <span className="nav-icon">💬</span>
          <span className="nav-label">채팅</span>
        </button>
        <button 
          className={`nav-item ${activeTab === 'settings' ? 'active' : ''}`}
          onClick={() => setActiveTab('settings')}
        >
          <span className="nav-icon">⚙️</span>
          <span className="nav-label">설정</span>
        </button>
      </nav>
    </div>
  );
}

const rootEl = document.getElementById('root');
if (rootEl) {
  ReactDOM.createRoot(rootEl).render(<MobileApp />);
}
